package master

import (
	"database/sql"
	"net/http"
	"strings"

	"super-ngp/internal/protocol"
	"super-ngp/internal/worker"
)

func (s *Server) upstreamRoutes() {
	s.route("POST /api/upstreams/probe", true, s.probeUpstream)
	s.route("POST /api/upstreams/preview", true, s.previewUpstream)
	s.route("POST /api/upstreams/batch-delete", true, s.batchDeleteUpstreams)
	s.route("DELETE /api/upstreams/{id}", true, func(_ http.ResponseWriter, r *http.Request) (any, error) {
		return ok(), s.deleteUpstreams([]string{r.PathValue("id")})
	})
}

func renderUpstreamConfig(u protocol.Upstream) (string, error) {
	config, err := worker.RenderUpstream(u)
	if err != nil {
		return "", problem(400, "上游配置无效：%s", err)
	}
	return config, nil
}

func (s *Server) previewUpstream(_ http.ResponseWriter, r *http.Request) (any, error) {
	var in struct {
		Upstream protocol.Upstream `json:"upstream"`
		NodeID   string            `json:"nodeId"`
	}
	if err := read(r, &in); err != nil {
		return nil, err
	}
	u := in.Upstream
	if u.ID == "" {
		u.ID = "preview"
	}
	if len(u.NodeIDs) > 1024 || len(u.NodeServers) > 1024 {
		return nil, problem(400, "上游 Worker 数量超过上限")
	}
	if u.Scope != "" && u.Scope != "shared" && u.Scope != "workers" {
		return nil, problem(400, "上游范围须为 shared 或 workers")
	}
	if in.NodeID == "" {
		if len(u.Servers) == 0 {
			if len(u.NodeServers) > 0 {
				return nil, problem(400, "此上游仅配置了节点后端，请选择 Worker 预览")
			}
			return nil, problem(400, "请先填写默认后端地址或选择 Worker")
		}
		// With no node selected this endpoint always shows the default configuration.
		u.NodeServers = nil
	} else if _, err := mappingNode(s.db, in.NodeID); err != nil {
		return nil, err
	}
	resolved, err := resolveUpstream(u, in.NodeID)
	if err != nil {
		return nil, err
	}
	if len(resolved.Servers) > 1024 {
		return nil, problem(400, "每组后端最多允许 1024 个地址")
	}
	config, err := renderUpstreamConfig(resolved)
	return map[string]string{"config": config}, err
}

func (s *Server) batchDeleteUpstreams(_ http.ResponseWriter, r *http.Request) (any, error) {
	var in struct {
		IDs []string `json:"ids"`
	}
	if err := read(r, &in); err != nil {
		return nil, err
	}
	if len(in.IDs) == 0 || len(in.IDs) > 100 {
		return nil, problem(400, "每次请选择 1 至 100 个上游")
	}
	return map[string]int{"deleted": len(in.IDs)}, s.deleteUpstreams(in.IDs)
}

func (s *Server) deleteUpstreams(ids []string) error {
	selected := make(map[string]bool, len(ids))
	for _, id := range ids {
		if strings.TrimSpace(id) == "" || selected[id] {
			return problem(400, "上游 ID 不能为空或重复")
		}
		selected[id] = true
	}
	return transaction(s.db, func(tx *sql.Tx) error {
		streams, err := list[streamDraft](tx, "stream")
		if err != nil {
			return err
		}
		for _, stream := range streams {
			if selected[stream.UpstreamID] {
				return problem(409, "四层入口 %s 正在使用上游 %s", stream.Name, stream.UpstreamID)
			}
		}
		sites, err := list[protocol.Site](tx, "site")
		if err != nil {
			return err
		}
		for _, site := range sites {
			for _, route := range site.Routes {
				if selected[route.UpstreamID] {
					return problem(409, "服务 %s 正在使用上游 %s", site.Name, route.UpstreamID)
				}
			}
		}
		for _, id := range ids {
			if err := remove(tx, "upstream", id); err != nil {
				return err
			}
			if err := storeTagBinding(tx, tagBinding{Kind: "upstream", ID: id}); err != nil {
				return err
			}
		}
		return nil
	})
}
