package master

import (
	"bytes"
	"database/sql"
	"errors"
	"io/fs"
	"net/http"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"time"

	"golang.org/x/crypto/bcrypt"
)

func (s *Server) accountRoutes() {
	s.route("PUT /api/account/password", true, s.changePassword)
	s.route("POST /api/account/logout-others", true, func(_ http.ResponseWriter, r *http.Request) (any, error) {
		cookie, _ := r.Cookie("ngp_session")
		result, err := s.db.Exec("DELETE FROM sessions WHERE hash<>?", hash(cookie.Value))
		if err != nil {
			return nil, err
		}
		removed, err := result.RowsAffected()
		return map[string]int64{"removed": removed}, err
	})
	s.route("GET /api/system/about", true, s.systemAbout)
}

func (s *Server) changePassword(_ http.ResponseWriter, r *http.Request) (any, error) {
	var input struct {
		CurrentPassword string `json:"currentPassword"`
		NewPassword     string `json:"newPassword"`
	}
	if err := read(r, &input); err != nil {
		return nil, err
	}
	if len(input.NewPassword) < 10 || len(input.NewPassword) > 72 {
		return nil, problem(400, "新密码长度须为 10–72 字节")
	}
	admin, err := load[administrator](s.db, "system", "admin")
	if err != nil {
		return nil, err
	}
	if bcrypt.CompareHashAndPassword(admin.Hash, []byte(input.CurrentPassword)) != nil {
		return nil, problem(400, "当前密码不正确")
	}
	digest, err := bcrypt.GenerateFromPassword([]byte(input.NewPassword), bcrypt.DefaultCost)
	if err != nil {
		return nil, err
	}
	cookie, _ := r.Cookie("ngp_session")
	err = transaction(s.db, func(tx *sql.Tx) error {
		var active int
		if err := tx.QueryRow("SELECT 1 FROM sessions WHERE hash=? AND expires>?", hash(cookie.Value), time.Now().Unix()).Scan(&active); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return problem(401, "登录已过期，请重新登录")
			}
			return err
		}
		current, err := load[administrator](tx, "system", "admin")
		if err != nil {
			return err
		}
		if !bytes.Equal(current.Hash, admin.Hash) {
			return problem(409, "密码已变更，请重新输入当前密码")
		}
		current.Hash = digest
		if err := put(tx, "system", "admin", current); err != nil {
			return err
		}
		_, err = tx.Exec("DELETE FROM sessions WHERE hash<>?", hash(cookie.Value))
		return err
	})
	return ok(), err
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
