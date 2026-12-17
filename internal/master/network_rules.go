package master

import (
	"bytes"
	"compress/gzip"
	"context"
	"database/sql"
	"errors"
	"io"
	"net/http"
	"strings"
	"time"

	"super-ngp/internal/protocol"
)

const networkKind = "network-list"

type networkList struct {
	Policy  *geoPolicy `json:"policy,omitempty"`
	ID      string     `json:"id"`
	Name    string     `json:"name"`
	URL     string     `json:"url,omitempty"`
	Regions []string   `json:"regions,omitempty"`
	Daily   bool       `json:"daily,omitempty"`
	Digest  string     `json:"digest"`
	Count   int        `json:"count"`
	Size    int        `json:"size"`
	Updated time.Time  `json:"updated"`
	Error   string     `json:"error,omitempty"`
}

func (s *Server) networkRoutes() {
	s.conditionalRoute("GET /api/geo-rules", s.listGeoRules)
	s.route("POST /api/geo-rules", true, s.saveGeoRule)
	s.route("PUT /api/geo-rules/{id}", true, s.saveGeoRule)
	s.route("DELETE /api/geo-rules/{id}", true, s.deleteGeoRule)
	s.conditionalRoute("GET /api/network-lists", func(http.ResponseWriter, *http.Request) (any, error) {
		return queryJSON[networkList](s.db, "SELECT body FROM objects WHERE kind=? AND id NOT GLOB 'region_*' ORDER BY rowid", networkKind)
	})
	s.route("POST /api/network-lists", true, s.saveNetworks)
	s.route("POST /api/network-lists/{id}/refresh", true, s.saveNetworks)
	s.route("DELETE /api/network-lists/{id}", true, s.deleteNetworks)
	s.route("GET "+protocol.NetworkFilePath+"{digest}", false, s.networkFile)
}

func (s *Server) networkFile(w http.ResponseWriter, r *http.Request) (any, error) {
	node, err := workerIdentity(s.db, r)
	if err != nil {
		return nil, err
	}
	digest := r.PathValue("digest")
	n, err := activeNode(s.db, node)
	if err != nil {
		return nil, err
	}
	snap, err := revision(s.db, node, n.DesiredRevision)
	if err != nil {
		return nil, err
	}
	for _, site := range snap.Sites {
		if site.Protection == nil {
			continue
		}
		for _, ref := range site.Protection.Lists {
			if ref.Digest != digest {
				continue
			}
			var data []byte
			if err := s.db.QueryRow("SELECT data FROM network_files WHERE digest=?", digest).Scan(&data); err != nil {
				return nil, err
			}
			w.Header().Set("Content-Type", "application/octet-stream")
			if acceptsJSONGzip(r.Header.Get("Accept-Encoding")) {
				w.Header().Set("Content-Encoding", "gzip")
				_, _ = w.Write(data)
			} else {
				stream, err := gzip.NewReader(bytes.NewReader(data))
				if err != nil {
					return nil, err
				}
				defer stream.Close()
				_, _ = io.Copy(w, stream)
			}
			return nil, nil
		}
	}
	return nil, problem(404, "数据集不在当前机器的目标配置中")
}

func (s *Server) saveNetworks(_ http.ResponseWriter, r *http.Request) (any, error) {
	if !s.networkMu.TryLock() {
		return nil, problem(409, "正在处理另一份 IP 数据集")
	}
	defer s.networkMu.Unlock()
	var item networkList
	if key := r.PathValue("id"); key != "" {
		if strings.HasPrefix(key, "region_") {
			return nil, problem(404, "数据集不存在")
		}
		var err error
		if item, err = load[networkList](s.db, networkKind, key); err != nil {
			return nil, err
		}
	} else {
		var input struct {
			Name    string   `json:"name"`
			URL     string   `json:"url"`
			Regions []string `json:"regions"`
			Daily   bool     `json:"daily"`
		}
		if err := read(r, &input); err != nil {
			return nil, err
		}
		item = networkList{ID: id(), Name: strings.TrimSpace(input.Name), URL: strings.TrimSpace(input.URL), Regions: input.Regions, Daily: input.Daily}
		if item.Name == "" || len(item.Name) > 100 || len(item.Regions) > 256 || (item.URL == "") == (len(item.Regions) == 0) {
			return nil, problem(400, "请填写名称，并选择地区或提供一个 HTTPS 订阅地址")
		}
	}
	err := s.refreshNetworks(r.Context(), &item)
	return item, err
}

func (s *Server) readNetworks(ctx context.Context, item networkList) (networks, error) {
	if item.URL != "" {
		ctx, cancel := context.WithTimeout(ctx, 45*time.Second)
		defer cancel()
		resp, err := networkDownload(ctx, item.URL)
		if err != nil {
			return nil, err
		}
		defer resp.Body.Close()
		return parseFeed(resp.Body)
	}
	db, _, err := openGeoIP(s.geoIPPath())
	if err != nil {
		return nil, errors.New("请先下载并校验 IP 地理位置库")
	}
	defer db.Close()
	// Emit exceptions to the unknown-IP default. Invert only for known countries.
	inverse := item.Policy != nil && (item.Policy.Mode == "allow") != item.Policy.BlockUnknown
	return selectRegions(ctx, db, item.Regions, inverse)
}

// Only replace a digest already referenced by a published revision. Publishing
// a changed feed must not pull in unrelated edits to sites or access policies.
func (s *Server) refreshNetworks(ctx context.Context, item *networkList) error {
	ranges, err := s.readNetworks(ctx, *item)
	if err != nil {
		return problem(400, "%s", err)
	}
	return s.storeNetworks(item, ranges)
}

func (s *Server) storeNetworks(item *networkList, ranges networks) error {
	data, digest, err := ranges.geoFile(item.Policy != nil && item.Policy.BlockUnknown)
	if err != nil {
		return problem(400, "%s", err)
	}
	old := item.Digest
	item.Count, item.Size, item.Digest, item.Updated, item.Error = len(ranges), len(data), digest, time.Now().UTC(), ""
	if old == digest {
		return put(s.db, networkKind, item.ID, *item)
	}
	var gz bytes.Buffer
	z := gzip.NewWriter(&gz)
	if _, err = z.Write(data); err != nil {
		return err
	}
	if err = z.Close(); err != nil {
		return err
	}
	var changed []string
	err = transaction(s.db, func(tx *sql.Tx) error {
		if _, err := tx.Exec("INSERT OR IGNORE INTO network_files(digest,data) VALUES(?,?)", digest, gz.Bytes()); err != nil {
			return err
		}
		if err := put(tx, networkKind, item.ID, *item); err != nil {
			return err
		}
		if old == "" {
			if item.Policy != nil {
				return pruneNetworks(tx, "")
			}
			return nil
		}
		nodes, err := list[Node](tx, "node")
		if err != nil {
			return err
		}
		for _, n := range nodes {
			if n.DesiredRevision == 0 || n.RetiredAt != nil || n.DetachPending {
				continue
			}
			snap, err := revision(tx, n.ID, n.DesiredRevision)
			if err != nil {
				return err
			}
			update := false
			for _, site := range snap.Sites {
				if site.Protection == nil {
					continue
				}
				for j, ref := range site.Protection.Lists {
					if ref.ID == item.ID && ref.Digest != digest && (item.Policy == nil || ref.Digest == old) {
						site.Protection.Lists[j].Digest = digest
						update = true
					}
				}
			}
			if !update {
				continue
			}
			if err := guardMigration(tx, n.ID); err != nil {
				return err
			}
			if err := saveRevision(tx, &n, snap); err != nil {
				return err
			}
			changed = append(changed, n.ID)
		}
		return pruneNetworks(tx, old)
	})
	if err == nil && len(changed) > 0 {
		s.wake(changed...)
	}
	return err
}

func (s *Server) updateNetworkLists(geo bool) {
	if geo {
		s.networkMu.Lock()
	} else if !s.networkMu.TryLock() {
		return
	}
	defer s.networkMu.Unlock()
	items, err := list[networkList](s.db, networkKind)
	if err != nil {
		return
	}
	for _, item := range items {
		if s.ctx.Err() != nil {
			return
		}
		if geo != (item.URL == "") || (!geo && (!item.Daily || time.Since(item.Updated) < 24*time.Hour)) {
			continue
		}
		original := item
		if err := s.refreshNetworks(s.ctx, &item); err != nil {
			_, original.Error = statusOf(err)
			_ = put(s.db, networkKind, original.ID, original)
		}
	}
}

func (s *Server) deleteNetworks(_ http.ResponseWriter, r *http.Request) (any, error) {
	if !s.networkMu.TryLock() {
		return nil, problem(409, "IP 数据集正在更新")
	}
	defer s.networkMu.Unlock()
	key := r.PathValue("id")
	if strings.HasPrefix(key, "region_") {
		return nil, problem(404, "数据集不存在")
	}
	err := transaction(s.db, func(tx *sql.Tx) error {
		sites, err := list[protocol.Site](tx, "site")
		if err != nil {
			return err
		}
		for _, site := range sites {
			if site.Protection == nil {
				continue
			}
			for _, ref := range site.Protection.Lists {
				if ref.ID == key {
					return problem(409, "服务「%s」仍在使用该数据集，请先解除引用", site.Name)
				}
			}
		}
		if err := remove(tx, networkKind, key); err != nil {
			return err
		}
		return pruneNetworks(tx, "")
	})
	return map[string]bool{"removed": err == nil}, err
}

func pruneNetworks(tx *sql.Tx, digest string) error {
	_, err := tx.Exec(`DELETE FROM network_files WHERE (?='' OR digest=?) AND NOT EXISTS
 (SELECT 1 FROM objects WHERE kind=? AND instr(body,network_files.digest)>0)
 AND NOT EXISTS (SELECT 1 FROM revisions WHERE instr(body,network_files.digest)>0)`, digest, digest, networkKind)
	return err
}
