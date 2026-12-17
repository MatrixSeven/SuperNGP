package master

import (
	"database/sql"
	"errors"
	"net/http"
	"reflect"
	"slices"
	"strings"

	"super-ngp/internal/protocol"
)

// Only the draft references a node and a shared group. A revision freezes
// the selected machine's actual addresses and weights, independently of HTTP.
type streamDraft struct {
	protocol.Stream
	NodeID     string `json:"nodeId"`
	Enabled    bool   `json:"enabled"`
	Target     string `json:"target,omitempty"`
	UpstreamID string `json:"upstreamId,omitempty"`
}

func (s *Server) streamRoutes() {
	s.conditionalRoute("GET /api/streams", func(http.ResponseWriter, *http.Request) (any, error) {
		return list[streamDraft](s.db, "stream")
	})
	s.route("POST /api/streams", true, s.saveStream)
	s.route("PUT /api/streams/{id}", true, s.saveStream)
	s.route("DELETE /api/streams/{id}", true, func(_ http.ResponseWriter, r *http.Request) (any, error) {
		return ok(), remove(s.db, "stream", r.PathValue("id"))
	})
}

func (s *Server) saveStream(_ http.ResponseWriter, r *http.Request) (any, error) {
	var draft streamDraft
	if err := read(r, &draft); err != nil {
		return nil, err
	}
	draft.Name, draft.ListenIP, draft.Target = strings.TrimSpace(draft.Name), strings.TrimSpace(draft.ListenIP), strings.TrimSpace(draft.Target)
	if draft.Name == "" || len(draft.Name) > 128 || draft.NodeID == "" || (draft.Target == "") == (draft.UpstreamID == "") || draft.Servers != nil || draft.Algorithm != "" {
		return nil, problem(400, "请填写四层入口名称、机器和一个目标地址或上游组")
	}
	err := transaction(s.db, func(tx *sql.Tx) error {
		n, err := mappingNode(tx, draft.NodeID)
		if err != nil {
			return err
		}
		draft.ID, err = objectID(tx, r, "stream")
		if err != nil {
			return err
		}
		item, err := draft.resolve(tx)
		if err != nil {
			return err
		}
		check := protocol.Snapshot{Streams: []protocol.Stream{item}}
		if draft.Enabled {
			if err = checkStreams(n, check.Streams); err != nil {
				return err
			}
			existing, err := nodeStreams(tx, n.ID)
			if err != nil {
				return err
			}
			for _, other := range existing {
				if other.ID != item.ID {
					check.Streams = append(check.Streams, other)
				}
			}
			sites, err := snapshotSites(tx)
			if err != nil {
				return err
			}
			for _, site := range sites {
				if draft.conflicts(site) {
					return problem(409, "TCP 端口 %d 已由服务 %s 使用", item.Port, site.Name)
				}
			}
		}
		if _, err = validateRendered(check); err != nil {
			return err
		}
		return put(tx, "stream", draft.ID, draft)
	})
	return draft, err
}

func (d streamDraft) conflicts(site protocol.Site) bool {
	if !d.Enabled || !site.Enabled || d.Protocol != "tcp" || !slices.Contains(site.NodeIDs, d.NodeID) {
		return false
	}
	v6 := strings.Contains(d.ListenIP, ":")
	return d.Port == site.HTTPPort && (!v6 || site.HTTPListenIPv6()) || d.Port == site.HTTPSPort && (!v6 || site.IPv6)
}

func checkSiteStreams(db queryer, site protocol.Site) error {
	if !site.Enabled || len(site.NodeIDs) == 0 {
		return nil
	}
	streams, err := list[streamDraft](db, "stream")
	if err != nil {
		return err
	}
	for _, stream := range streams {
		if stream.conflicts(site) {
			return problem(409, "TCP 端口 %d 已由四层入口 %s 使用", stream.Port, stream.Name)
		}
	}
	return nil
}

func (d streamDraft) resolve(db queryer) (protocol.Stream, error) {
	item := d.Stream
	if d.UpstreamID == "" {
		item.Servers = []protocol.UpstreamServer{{Address: d.Target}}
		return item, nil
	}
	u, err := snapshotRef[protocol.Upstream](db, "upstream", d.UpstreamID)
	if errors.Is(err, sql.ErrNoRows) {
		return item, problem(400, "四层入口 %s 引用的上游不存在", d.Name)
	}
	if err != nil {
		return item, err
	}
	resolved, err := resolveStreamUpstream(u, d)
	if err != nil {
		return item, err
	}
	item.Servers, item.Algorithm = resolved.Servers, resolved.Algorithm
	return item, nil
}

func resolveStreamUpstream(u protocol.Upstream, d streamDraft) (protocol.Upstream, error) {
	if u.Algorithm == "ip_hash" {
		return u, problem(409, "四层入口 %s 不支持 HTTP 的 IP 哈希算法，请选择轮询或最少连接", d.Name)
	}
	resolved, err := resolveUpstream(u, d.NodeID)
	if err != nil {
		return u, problem(409, "四层入口 %s 无法使用该上游：%s", d.Name, err)
	}
	return resolved, nil
}

func nodeStreams(db queryer, node string) ([]protocol.Stream, error) {
	drafts, err := queryJSON[streamDraft](db, "SELECT body FROM objects WHERE kind='stream' AND json_extract(CAST(body AS TEXT),'$.nodeId')=? ORDER BY rowid", node)
	if err != nil {
		return nil, err
	}
	var streams []protocol.Stream
	for _, draft := range drafts {
		if draft.Enabled {
			item, err := draft.resolve(db)
			if err != nil {
				return nil, err
			}
			streams = append(streams, item)
		}
	}
	return streams, nil
}

func checkStreams(n Node, streams []protocol.Stream) error {
	for _, stream := range streams {
		capability := protocol.StreamTCP
		if stream.Protocol == "udp" {
			if n.OS == "windows" {
				return problem(409, "Windows 版 Nginx 不支持 UDP 转发")
			}
			capability = protocol.StreamUDP
		}
		if !slices.Contains(n.Capabilities, capability) {
			return problem(409, "机器 %s 尚未报告 %s 转发能力，请升级 Worker，确认 Nginx 内置 stream 或配置兼容模块后重启 Worker", n.Name, strings.ToUpper(stream.Protocol))
		}
	}
	return nil
}

func streamChanges(before, after []protocol.Stream) []publishChange {
	old := make(map[string]protocol.Stream, len(before))
	for _, item := range before {
		old[item.ID] = item
	}
	var changes []publishChange
	change := func(item protocol.Stream, kind string) {
		changes = append(changes, publishChange{SiteID: "stream:" + item.ID, Name: strings.ToUpper(item.Protocol) + " 转发 · " + item.Name, Kind: kind})
	}
	for _, item := range after {
		if previous, ok := old[item.ID]; !ok {
			change(item, "added")
		} else if previous.Name = item.Name; !reflect.DeepEqual(previous, item) {
			change(item, "updated")
		}
		delete(old, item.ID)
	}
	for _, item := range before {
		if _, ok := old[item.ID]; ok {
			change(item, "removed")
		}
	}
	return changes
}
