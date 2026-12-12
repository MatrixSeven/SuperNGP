package master

import (
	"database/sql"
	"encoding/hex"
	"net/http"
	"strings"

	"super-ngp/internal/protocol"
)

func normalizeRoutes(site *protocol.Site) {
	if site.Routes == nil {
		site.Routes = []protocol.Route{}
	}
}

// Hash the complete stored draft, including fields edited by separate actions.
// Compute this before stripping large ingress bodies from summary responses.
func siteDraft(site protocol.Site) protocol.Site {
	normalizeRoutes(&site)
	hash := siteFingerprint(site)
	site.DraftVersion = hex.EncodeToString(hash[:])
	return site
}

func checkDraftVersion(current protocol.Site, version string) error {
	if version != siteDraft(current).DraftVersion {
		return problem(409, "服务草稿已变化或缺少版本，请核对最新配置后再保存")
	}
	return nil
}

func (s *Server) renameSite(_ http.ResponseWriter, r *http.Request) (any, error) {
	var in struct {
		Name         string `json:"name"`
		DraftVersion string `json:"draftVersion"`
	}
	if err := read(r, &in); err != nil {
		return nil, err
	}
	in.Name = strings.TrimSpace(in.Name)
	if in.Name == "" || len(in.Name) > 128 {
		return nil, problem(400, "服务名称无效")
	}
	var site protocol.Site
	err := transaction(s.db, func(tx *sql.Tx) error {
		var err error
		site, err = load[protocol.Site](tx, "site", r.PathValue("id"))
		if err != nil {
			return err
		}
		if err = checkDraftVersion(site, in.DraftVersion); err != nil {
			return err
		}
		site.Name = in.Name
		return put(tx, "site", site.ID, site)
	})
	return siteDraft(site), err
}
