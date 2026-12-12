package master

import (
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"path"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"

	"super-ngp/internal/protocol"
)

type migrationHealthCheck struct {
	Method         string `json:"method"`
	Path           string `json:"path"`
	ExpectedStatus string `json:"expectedStatus"`
}

type statusRange struct{ first, last int }
type migrationProbe struct {
	method, path, expected string
	accepted               []statusRange
}

func statusRanges(text string) ([]statusRange, error) {
	if len(text) == 0 || len(text) > 128 {
		return nil, problem(400, "请填写接受的 HTTP 状态，例如 200-299,401")
	}
	var ranges []statusRange
	for _, segment := range strings.Split(text, ",") {
		start, end, interval := strings.Cut(strings.TrimSpace(segment), "-")
		if !interval {
			end = start
		}
		start, end = strings.TrimSpace(start), strings.TrimSpace(end)
		lo, err1 := strconv.Atoi(start)
		hi, err2 := strconv.Atoi(end)
		if len(start) != 3 || len(end) != 3 || err1 != nil || err2 != nil || lo < 200 || hi > 499 || hi < lo {
			return nil, problem(400, "HTTP 状态须为 200–499 中的明确状态或范围，例如 200-299,401")
		}
		ranges = append(ranges, statusRange{lo, hi})
	}
	return ranges, nil
}

func siteMigrationProbes(site protocol.Site, check *migrationHealthCheck) ([]migrationProbe, error) {
	if check == nil {
		// A custom ingress may have no structured routes. Probe its origin,
		// without adding a synthetic route to the draft or delivered snapshot.
		if len(site.Routes) == 0 && (site.ManagedIngress != nil || site.LocalIngress != "") {
			return []migrationProbe{{http.MethodHead, "/", "200-399", []statusRange{{200, 399}}}}, nil
		}
		probes := make([]migrationProbe, 0, len(site.Routes))
		for _, r := range site.Routes {
			probes = append(probes, migrationProbe{http.MethodHead, r.Path, "200-399", []statusRange{{200, 399}}})
		}
		return probes, nil
	}
	if check.Method != http.MethodHead && check.Method != http.MethodGet {
		return nil, problem(400, "服务 %s 的验证方法须为 GET 或 HEAD", site.Name)
	}
	// Only an origin path inside a configured route is eligible. The dial
	// address, virtual host, TLS name and listeners always come from the frozen site.
	p := check.Path
	u, err := url.ParseRequestURI(p)
	if err != nil || len(p) > 2048 || !strings.HasPrefix(p, "/") || strings.ContainsAny(p, "?#\\") || strings.Contains(p, "//") || strings.IndexFunc(p, unicode.IsSpace) >= 0 || u.Path != p || (p != "/" && path.Clean(p) != strings.TrimSuffix(p, "/")) {
		return nil, problem(400, "服务 %s 的健康路径须为站内绝对路径，不含查询、片段或转义字符", site.Name)
	}
	if !slices.ContainsFunc(site.Routes, func(r protocol.Route) bool { return strings.HasPrefix(p, r.Path) }) {
		return nil, problem(400, "服务 %s 的健康路径未匹配任何已配置的路由", site.Name)
	}
	accepted, err := statusRanges(check.ExpectedStatus)
	if err != nil {
		return nil, err
	}
	return []migrationProbe{{check.Method, p, check.ExpectedStatus, accepted}}, nil
}

func validateHealthChecks(checks map[string]migrationHealthCheck, moving []string, snap protocol.Snapshot) error {
	for id, rule := range checks {
		idx := slices.IndexFunc(snap.Sites, func(site protocol.Site) bool { return site.ID == id })
		if idx < 0 || !slices.Contains(moving, id) {
			return problem(400, "健康检查只能配置在本次迁移的启用服务上")
		}
		if _, err := siteMigrationProbes(snap.Sites[idx], &rule); err != nil {
			return err
		}
	}
	return nil
}

func (m *migration) invalidateProbes() {
	m.Status = "staged"
	m.VerifiedAt = time.Time{}
	m.VerifiedAddress = ""
	m.Probes = nil
	m.LastError = ""
	m.ProbeVersion++
}

func (s *Server) editMigrationHealth(_ http.ResponseWriter, r *http.Request) (any, error) {
	var input struct {
		Checks  map[string]migrationHealthCheck `json:"healthChecks"`
		Version *uint64                         `json:"probeVersion"`
	}
	if err := read(r, &input); err != nil {
		return nil, err
	}
	if input.Checks == nil || input.Version == nil {
		return nil, problem(400, "请提交健康检查配置及当前版本")
	}
	var m migration
	err := transaction(s.db, func(tx *sql.Tx) error {
		var err error
		m, err = load[migration](tx, "migration", r.PathValue("id"))
		if err != nil {
			return err
		}
		if !activeMigration(m) || m.ProbeVersion != *input.Version {
			return problem(409, "迁移或检查版本已变化，请刷新后重新编辑")
		}
		snap, err := revision(tx, m.TargetID, m.TargetRevision)
		if err != nil {
			return err
		}
		if err = validateHealthChecks(input.Checks, m.SiteIDs, snap); err != nil {
			return err
		}
		m.HealthChecks = input.Checks
		m.invalidateProbes()
		return put(tx, "migration", m.ID, m)
	})
	return m, err
}

func (p migrationProbe) result(target string, status int) (string, error) {
	result := fmt.Sprintf("%s %s → HTTP %d（接受 %s）", p.method, target, status, p.expected)
	if !slices.ContainsFunc(p.accepted, func(r statusRange) bool { return r.first <= status && status <= r.last }) {
		return result, errors.New(result)
	}
	return result, nil
}
