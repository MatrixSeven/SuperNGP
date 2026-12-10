package master

import (
	"errors"
	"io/fs"
	"net/http"
	"path/filepath"
	"runtime"
	"runtime/debug"
)

func (s *Server) accountRoutes() {
	s.route("GET /api/auth/password", false, s.passwordStatus)
	s.route("POST /api/login", false, s.passwordLogin)
	s.route("GET /api/account/password", true, s.accountPassword)
	s.route("PUT /api/account/password", true, s.setAccountPassword)
	s.route("PUT /api/system/password-login", true, s.setPasswordPolicy)
	s.route("POST /api/account/logout-others", true, func(_ http.ResponseWriter, r *http.Request) (any, error) {
		cookie, _ := r.Cookie("ngp_session")
		userID, err := sessionUserID(s.db, r)
		if err != nil {
			return nil, err
		}
		result, err := s.db.Exec("DELETE FROM sessions WHERE user_id=? AND hash<>?", userID, hash(cookie.Value))
		if err != nil {
			return nil, err
		}
		removed, err := result.RowsAffected()
		return map[string]int64{"removed": removed}, err
	})
	s.route("GET /api/system/about", true, s.systemAbout)
}

func (s *Server) systemAbout(_ http.ResponseWriter, r *http.Request) (any, error) {
	result := struct {
		Version          string `json:"version"`
		GoVersion        string `json:"goVersion"`
		Platform         string `json:"platform"`
		Revision         string `json:"revision,omitempty"`
		BuiltAt          string `json:"builtAt,omitempty"`
		DataBytes        *int64 `json:"dataBytes,omitempty"`
		DataUsagePartial bool   `json:"dataUsagePartial,omitempty"`
	}{Version: s.opts.Version, GoVersion: runtime.Version(), Platform: runtime.GOOS + "/" + runtime.GOARCH}
	if build, ok := debug.ReadBuildInfo(); ok {
		for _, setting := range build.Settings {
			switch setting.Key {
			case "vcs.revision":
				result.Revision = setting.Value
			case "vcs.time":
				result.BuiltAt = setting.Value
			}
		}
	}
	root := filepath.Clean(s.opts.DataDir)
	var total int64
	err := filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
		if err := r.Context().Err(); err != nil {
			return err
		}
		if err != nil {
			if path == root {
				return err
			}
			// WAL files or temporary releases can disappear while traversing.
			result.DataUsagePartial = result.DataUsagePartial || !errors.Is(err, fs.ErrNotExist)
			return nil
		}
		if !entry.Type().IsRegular() {
			return nil
		}
		info, err := entry.Info()
		if err == nil {
			total += info.Size()
		} else if !errors.Is(err, fs.ErrNotExist) {
			result.DataUsagePartial = true
		}
		return nil
	})
	if err := r.Context().Err(); err != nil {
		return nil, err
	}
	if err == nil {
		result.DataBytes = &total
	}
	return result, nil
}
