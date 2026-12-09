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
		Version   string `json:"version"`
		GoVersion string `json:"goVersion"`
		Platform  string `json:"platform"`
		Revision  string `json:"revision,omitempty"`
		BuiltAt   string `json:"builtAt,omitempty"`
		DataBytes int64  `json:"dataBytes"`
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
	err := filepath.WalkDir(s.opts.DataDir, func(_ string, entry fs.DirEntry, err error) error {
		if errors.Is(err, fs.ErrNotExist) {
			return nil // WAL files or temporary releases can disappear while traversing.
		}
		if err != nil {
			return err
		}
		if err := r.Context().Err(); err != nil {
			return err
		}
		if !entry.Type().IsRegular() {
			return nil
		}
		info, err := entry.Info()
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		if err == nil {
			result.DataBytes += info.Size()
		}
		return err
	})
	return result, err
}
