package master

import (
	"bytes"
	"database/sql"
	"errors"
	"net/http"
	"regexp"
	"strings"

	"golang.org/x/crypto/bcrypt"
)

const (
	passwordPolicyID     = "password-login"
	passwordKind         = "console-password"
	passwordDisabledText = "当前禁止帐号密码登录"
	// Use the same bcrypt cost for unknown logins and real accounts.
	passwordDummyHash = "$2b$10$waVvvPz3fBD47g4jnRmlmOwFIimE1QZdOjNZxMtj21gj8Gp7dFuvy"
)

var loginNamePattern = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{2,39}$`)

type passwordCredential struct {
	UserID string `json:"userId"`
	Hash   []byte `json:"hash"`
}

type passwordInput struct {
	Username string `json:"username"`
	Password string `json:"password"`
}

func passwordLoginEnabled(db queryer) (bool, error) {
	enabled, err := load[bool](db, "system", passwordPolicyID)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	return enabled, err
}

func (s *Server) passwordStatus(_ http.ResponseWriter, _ *http.Request) (any, error) {
	enabled, err := passwordLoginEnabled(s.db)
	return map[string]bool{"enabled": enabled}, err
}

func (s *Server) setPasswordPolicy(w http.ResponseWriter, r *http.Request) (any, error) {
	r.Body = http.MaxBytesReader(w, r.Body, 4096)
	var input struct {
		Enabled *bool `json:"enabled"`
	}
	if err := read(r, &input); err != nil {
		return nil, err
	}
	if input.Enabled == nil {
		return nil, problem(400, "请选择是否允许帐号密码登录")
	}
	return map[string]bool{"enabled": *input.Enabled}, put(s.db, "system", passwordPolicyID, *input.Enabled)
}

func (s *Server) accountPassword(_ http.ResponseWriter, r *http.Request) (any, error) {
	user, err := load[consoleUser](s.db, consoleUserKind, consoleOwner)
	if err != nil {
		return nil, err
	}
	enabled, err := passwordLoginEnabled(s.db)
	return struct {
		Enabled  bool   `json:"enabled"`
		Username string `json:"username"`
	}{Enabled: enabled, Username: user.LoginName}, err
}

func preparePassword(input passwordInput) (string, passwordCredential, error) {
	name := strings.ToLower(strings.TrimSpace(input.Username))
	if !loginNamePattern.MatchString(name) {
		return "", passwordCredential{}, problem(400, "登录帐号须为 3–40 位字母、数字、点、下划线或短横线，且以字母或数字开头")
	}
	if len(input.Password) < 12 || len(input.Password) > 72 {
		return "", passwordCredential{}, problem(400, "密码长度须为 12–72 字节")
	}
	passwordHash, err := bcrypt.GenerateFromPassword([]byte(input.Password), bcrypt.DefaultCost)
	return name, passwordCredential{UserID: consoleOwner, Hash: passwordHash}, err
}

func (s *Server) setAccountPassword(w http.ResponseWriter, r *http.Request) (any, error) {
	r.Body = http.MaxBytesReader(w, r.Body, 4096)
	var input passwordInput
	if err := read(r, &input); err != nil {
		return nil, err
	}
	name, credential, err := preparePassword(input)
	if err != nil {
		return nil, err
	}
	err = transaction(s.db, func(tx *sql.Tx) error {
		user, err := load[consoleUser](tx, consoleUserKind, consoleOwner)
		if err != nil {
			return err
		}
		return savePassword(tx, user, name, credential)
	})
	return map[string]string{"username": name}, err
}

func savePassword(tx *sql.Tx, user consoleUser, name string, credential passwordCredential) error {
	existing, err := load[passwordCredential](tx, passwordKind, name)
	if err == nil && existing.UserID != consoleOwner {
		return problem(409, "登录帐号已被使用")
	}
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	if user.LoginName != "" && user.LoginName != name {
		if _, err := tx.Exec("DELETE FROM objects WHERE kind=? AND id=?", passwordKind, user.LoginName); err != nil {
			return err
		}
	}
	if err := put(tx, passwordKind, name, credential); err != nil {
		return err
	}
	user.LoginName = name
	return put(tx, consoleUserKind, consoleOwner, user)
}

func issuePassword(tx *sql.Tx, user consoleUser, username string) (passwordInput, error) {
	input := passwordInput{Username: username, Password: secret(18)}
	name, credential, err := preparePassword(input)
	if err != nil {
		return passwordInput{}, err
	}
	if err := savePassword(tx, user, name, credential); err != nil {
		return passwordInput{}, err
	}
	input.Username = name
	return input, put(tx, "system", passwordPolicyID, true)
}

// ResetPassword enables password login and revokes the administrator's sessions.
func ResetPassword(dataDir string) (username, password string, err error) {
	path, err := existingMasterDB(dataDir)
	if err != nil {
		return "", "", err
	}
	db, err := sql.Open("sqlite", path+"?_pragma=busy_timeout(5000)&_txlock=immediate")
	if err != nil {
		return "", "", err
	}
	defer db.Close()

	var next passwordInput
	err = transaction(db, func(tx *sql.Tx) error {
		user, err := load[consoleUser](tx, consoleUserKind, consoleOwner)
		if err != nil {
			return err
		}
		if user.Disabled {
			return errors.New("管理员帐号已停用")
		}
		name := user.LoginName
		if name == "" {
			name = "admin"
		}
		next, err = issuePassword(tx, user, name)
		if err != nil {
			return err
		}
		_, err = tx.Exec("DELETE FROM sessions WHERE user_id=?", consoleOwner)
		return err
	})
	if err != nil {
		return "", "", err
	}
	return next.Username, next.Password, nil
}

func requirePasswordLogin(db queryer) error {
	enabled, err := passwordLoginEnabled(db)
	if err != nil {
		return err
	}
	if !enabled {
		return problem(403, passwordDisabledText)
	}
	return nil
}

func (s *Server) passwordLogin(w http.ResponseWriter, r *http.Request) (any, error) {
	if err := requirePasswordLogin(s.db); err != nil {
		return nil, err
	}
	if !s.consoleIP.allowed(r) {
		return nil, problem(403, "当前 IP 不在控制台白名单内")
	}
	r.Body = http.MaxBytesReader(w, r.Body, 4096)
	var input passwordInput
	if err := read(r, &input); err != nil {
		return nil, err
	}
	key := "password:" + consoleClientIP(r).String()
	if err := s.allowLoginAttempt(key); err != nil {
		return nil, err
	}
	name := strings.ToLower(strings.TrimSpace(input.Username))
	invalid := problem(401, "帐号或密码错误")
	if !loginNamePattern.MatchString(name) || len(input.Password) < 12 || len(input.Password) > 72 {
		return nil, invalid
	}
	credential, err := load[passwordCredential](s.db, passwordKind, name)
	if errors.Is(err, sql.ErrNoRows) {
		credential.Hash = []byte(passwordDummyHash)
	} else if err != nil {
		return nil, err
	}
	if bcrypt.CompareHashAndPassword(credential.Hash, []byte(input.Password)) != nil || credential.UserID != consoleOwner {
		return nil, invalid
	}
	username, err := s.startSession(w, r, func(tx *sql.Tx) error {
		// Recheck after bcrypt so a concurrent password change or policy update takes effect.
		if err := requirePasswordLogin(tx); err != nil {
			return err
		}
		active, err := load[passwordCredential](tx, passwordKind, name)
		if errors.Is(err, sql.ErrNoRows) {
			return invalid
		}
		if err != nil {
			return err
		}
		if active.UserID != credential.UserID || !bytes.Equal(active.Hash, credential.Hash) {
			return invalid
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	s.clearLoginAttempts(key)
	return map[string]string{"username": username, "version": s.opts.Version}, nil
}
