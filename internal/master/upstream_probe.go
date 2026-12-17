package master

import (
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"super-ngp/internal/protocol"
)

type upstreamProbeInput struct {
	NodeID      string `json:"nodeId"`
	SiteID      string `json:"siteId"`
	RouteIndex  int    `json:"routeIndex"`
	UpstreamID  string `json:"upstreamId"`
	ServerIndex int    `json:"serverIndex"`
	Head        bool   `json:"head"`
}

// Only the administrator may select a saved backend. Never forward a URL,
// request headers, arbitrary path or CA supplied by the probe request.
func resolveProbe(db queryer, in upstreamProbeInput) (protocol.UpstreamProbe, error) {
	p := protocol.UpstreamProbe{ID: id(), Head: in.Head}
	if (in.SiteID == "") == (in.UpstreamID == "") || in.NodeID == "" || in.ServerIndex < 0 {
		return p, problem(400, "请选择已保存的路由或上游组与一台机器")
	}
	n, err := mappingNode(db, in.NodeID)
	if err != nil {
		return p, err
	}
	if nodeStatus(n).Status != "online" || n.recovering() {
		return p, problem(409, "请先等待机器上线并完成恢复")
	}
	if !slices.Contains(n.Capabilities, protocol.UpstreamProbeCapability) {
		return p, problem(409, "请先升级机器上的 Worker 以支持连接测试")
	}
	path := "/"
	if in.SiteID != "" {
		site, err := load[protocol.Site](db, "site", in.SiteID)
		if err != nil {
			return p, err
		}
		if site.ManagedIngress != nil || site.LocalIngress != "" || !slices.Contains(site.NodeIDs, in.NodeID) || in.RouteIndex < 0 || in.RouteIndex >= len(site.Routes) {
			return p, problem(400, "该机器没有对应的常规路由")
		}
		route := site.Routes[in.RouteIndex]
		if route.Type == "static" {
			return p, problem(400, "静态目录没有可测试的后端")
		}
		p.Host = route.ProxyHost
		for _, domain := range site.Domains {
			if p.Host == "" && !strings.HasPrefix(domain, "*.") && !slices.Contains(site.DisabledDomains, domain) {
				p.Host = domain
				if protocol.HostIP(domain).Is6() {
					p.Host = "[" + domain + "]"
				}
			}
		}
		if !route.StripPrefix {
			path = route.Path
		}
		if route.UpstreamID == "" {
			u, err := url.Parse(route.Target)
			if err != nil || u.Host == "" || in.ServerIndex != 0 {
				return p, problem(400, "路由没有对应的后端")
			}
			p.Target, p.OriginTLS = route.Target, route.OriginTLS
			if u.Path == "" {
				p.Target += path
			}
			return p, nil
		}
		in.UpstreamID = route.UpstreamID
	}
	group, err := load[protocol.Upstream](db, "upstream", in.UpstreamID)
	if err != nil {
		return p, err
	}
	group, err = resolveUpstream(group, in.NodeID)
	if err != nil {
		return p, err
	}
	if in.ServerIndex >= len(group.Servers) {
		return p, problem(400, "该机器没有所选后端")
	}
	if group.Scheme == "" {
		group.Scheme = "http"
	}
	p.Target = group.Scheme + "://" + group.Servers[in.ServerIndex].Address + path
	p.GroupID, p.OriginTLS = group.ID, group.OriginTLS
	if p.Host == "" && p.OriginTLS != nil {
		p.Host = p.OriginTLS.ServerName
	}
	return p, nil
}

type upstreamProbeJob struct {
	probe  protocol.UpstreamProbe
	result chan *protocol.UpstreamResult
}

func (s *Server) probeUpstream(_ http.ResponseWriter, r *http.Request) (any, error) {
	var in upstreamProbeInput
	if err := read(r, &in); err != nil {
		return nil, err
	}
	p, err := resolveProbe(s.db, in)
	if err != nil {
		return nil, err
	}
	job := &upstreamProbeJob{probe: p, result: make(chan *protocol.UpstreamResult, 1)}
	s.nodeMu.Lock()
	if s.upstreamProbes == nil {
		s.upstreamProbes = make(map[string]*upstreamProbeJob)
	}
	if s.upstreamProbes[in.NodeID] != nil || len(s.upstreamProbes) >= 32 {
		s.nodeMu.Unlock()
		return nil, problem(429, "请等待正在进行的连接测试")
	}
	s.upstreamProbes[in.NodeID] = job
	s.nodeMu.Unlock()
	defer func() {
		s.nodeMu.Lock()
		if s.upstreamProbes[in.NodeID] == job {
			delete(s.upstreamProbes, in.NodeID)
		}
		s.nodeMu.Unlock()
	}()
	s.wake(in.NodeID)
	select {
	case result := <-job.result:
		if len(result.Steps) < 1 || len(result.Steps) > 4 {
			return nil, problem(502, "机器返回的测试步骤无效")
		}
		for _, step := range result.Steps {
			if !slices.Contains([]string{"DNS", "TCP", "TLS", "HTTP"}, step.Stage) || len(step.Detail) > 512 || step.Millis < 0 {
				return nil, problem(502, "机器返回的测试结果无效")
			}
		}
		return map[string]any{"target": p.Target, "host": p.Host, "steps": result.Steps}, nil
	case <-time.After(12 * time.Second):
		return nil, problem(504, "等待机器返回连接测试结果超时")
	case <-r.Context().Done():
		return nil, problem(408, "连接测试已取消")
	case <-s.ctx.Done():
		return nil, problem(503, "Master 正在关闭")
	}
}

func (s *Server) nextUpstreamProbe(node string) *protocol.UpstreamProbe {
	s.nodeMu.Lock()
	defer s.nodeMu.Unlock()
	if job := s.upstreamProbes[node]; job != nil {
		return &job.probe
	}
	return nil
}

func (s *Server) finishUpstreamProbe(node string, result *protocol.UpstreamResult) {
	s.nodeMu.Lock()
	defer s.nodeMu.Unlock()
	if job := s.upstreamProbes[node]; job != nil && job.probe.ID == result.ID {
		delete(s.upstreamProbes, node)
		job.result <- result
	}
}
