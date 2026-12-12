package master

import (
	"bytes"
	"database/sql"
	"errors"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/go-webauthn/webauthn/protocol"
	"github.com/go-webauthn/webauthn/webauthn"
)

const (
	passkeyKind           = "passkey"
	passkeyRegisterPath   = "/api/account/passkeys/register"
	passkeyLoginPath      = "/api/auth/passkey/login"
	passkeyTimeout        = 3 * time.Minute
	passkeyFlowCookieName = "ngp_passkey_flow"
)

type passkeyService struct {
	auth   *webauthn.WebAuthn
	origin *url.URL
	userID []byte
	mu     sync.Mutex
	flows  map[string]passkeyFlow
}

type passkeyFlow struct {
	started                 time.Time
	path, sessionHash, name string
	session                 webauthn.SessionData
}

type passkeySummary struct {
	ID         string     `json:"id"`
	Name       string     `json:"name"`
	CreatedAt  time.Time  `json:"createdAt"`
	LastUsedAt *time.Time `json:"lastUsedAt,omitempty"`
}

type passkeyRecord struct {
	passkeySummary
	Credential webauthn.Credential `json:"credential"`
	UserID     string              `json:"userId,omitempty"`
}

func (key passkeyRecord) owner() string {
	if key.UserID == "" {
		return legacyConsoleUser
	}
	return key.UserID
}

func (p *passkeyService) userHandle(userID string) []byte {
	if userID == legacyConsoleUser {
		return p.userID
	}
	return []byte(userID)
}

type passkeyUser struct {
	id          []byte
	name        string
	credentials []webauthn.Credential
}

func (u passkeyUser) WebAuthnID() []byte                         { return u.id }
func (u passkeyUser) WebAuthnName() string                       { return u.name }
func (u passkeyUser) WebAuthnDisplayName() string                { return u.name }
func (u passkeyUser) WebAuthnCredentials() []webauthn.Credential { return u.credentials }

func newPasskeyService(db *sql.DB, origin string) (*passkeyService, error) {
	u, err := url.Parse(origin)
	if err != nil || u.Hostname() == "" || net.ParseIP(u.Hostname()) != nil ||
		(u.Scheme != "https" && !(u.Scheme == "http" && u.Hostname() == "localhost")) {
		return nil, nil
	}
	timing := webauthn.TimeoutConfig{Enforce: true, Timeout: passkeyTimeout}
	a, err := webauthn.New(&webauthn.Config{
		RPID: strings.ToLower(u.Hostname()), RPDisplayName: "Super NGP", RPOrigins: []string{origin},
		AttestationPreference: protocol.PreferNoAttestation,
		AuthenticatorSelection: protocol.AuthenticatorSelection{
			ResidentKey: protocol.ResidentKeyRequirementRequired, RequireResidentKey: protocol.ResidentKeyRequired(),
			UserVerification: protocol.VerificationRequired,
		},
		Timeouts: webauthn.TimeoutsConfig{Login: timing, Registration: timing},
	})
	if err != nil {
		return nil, err
	}
	key, err := load[string](db, "system", "passkey-user")
	if errors.Is(err, sql.ErrNoRows) {
		key = secret(32)
		err = put(db, "system", "passkey-user", key)
	}
	if err != nil {
		return nil, err
	}
	return &passkeyService{auth: a, origin: u, userID: []byte(key), flows: make(map[string]passkeyFlow)}, nil
}

func (p *passkeyService) available(r *http.Request) bool {
	return p != nil && strings.EqualFold(p.origin.Host, r.Host)
}

func (p *passkeyService) saveFlow(w http.ResponseWriter, r *http.Request, flow passkeyFlow) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	now := time.Now()
	for id, item := range p.flows {
		if !item.session.Expires.After(now) {
			delete(p.flows, id)
		}
	}
	if old, err := r.Cookie(passkeyFlowCookieName); err == nil && p.flows[old.Value].path == flow.path {
		delete(p.flows, old.Value)
	}
	if len(p.flows) >= 256 {
		return problem(429, "通行密钥请求过多，请稍后再试")
	}
	id := secret(32)
	p.flows[id] = flow
	p.flowCookie(w, flow.path, id, int(passkeyTimeout.Seconds()))
	return nil
}

func (p *passkeyService) consumeFlow(w http.ResponseWriter, r *http.Request, path, sessionHash string) (passkeyFlow, error) {
	cookie, err := r.Cookie(passkeyFlowCookieName)
	if err == nil {
		p.flowCookie(w, path, "", -1)
		p.mu.Lock()
		flow, exists := p.flows[cookie.Value]
		if exists && flow.path == path && flow.sessionHash == sessionHash {
			delete(p.flows, cookie.Value)
			p.mu.Unlock()
			if flow.session.Expires.After(time.Now()) {
				return flow, nil
			}
		} else {
			p.mu.Unlock()
		}
	}
	return passkeyFlow{}, problem(400, "通行密钥请求已失效，请重试")
}

func (p *passkeyService) flowCookie(w http.ResponseWriter, path, value string, maxAge int) {
	http.SetCookie(w, &http.Cookie{Name: passkeyFlowCookieName, Value: value, Path: path,
		HttpOnly: true, Secure: p.origin.Scheme == "https", SameSite: http.SameSiteStrictMode, MaxAge: maxAge})
}

func (s *Server) passkeyRoutes() {
	s.route("GET /api/auth/passkey", false, func(_ http.ResponseWriter, r *http.Request) (any, error) {
		return map[string]bool{"enabled": s.passkeys.available(r) && s.consoleIP.allowed(r)}, nil
	})
	s.route("POST "+passkeyLoginPath+"/options", false, s.passkeyLoginOptions)
	s.route("POST "+passkeyLoginPath+"/finish", false, s.passkeyLoginFinish)
	s.route("GET /api/account/passkeys", true, s.passkeyList)
	s.route("POST "+passkeyRegisterPath+"/options", true, s.passkeyRegisterOptions)
	s.route("POST "+passkeyRegisterPath+"/finish", true, s.passkeyRegisterFinish)
	s.route("DELETE /api/account/passkeys/{id}", true, s.removePasskey)
}

func (s *Server) passkeyList(_ http.ResponseWriter, r *http.Request) (any, error) {
	owner, err := sessionUserID(s.db, r)
	if err != nil {
		return nil, err
	}
	items, err := list[passkeyRecord](s.db, passkeyKind)
	rows := make([]passkeySummary, 0, len(items))
	for _, item := range items {
		if item.owner() == owner {
			rows = append(rows, item.passkeySummary)
		}
	}
	return map[string]any{"enabled": s.passkeys.available(r), "items": rows}, err
}

func (s *Server) removePasskey(_ http.ResponseWriter, r *http.Request) (any, error) {
	err := transaction(s.db, func(tx *sql.Tx) error {
		owner, err := sessionUserID(tx, r)
		if err != nil {
			return err
		}
		key, err := load[passkeyRecord](tx, passkeyKind, r.PathValue("id"))
		if err != nil {
			return err
		}
		if key.owner() != owner {
			return sql.ErrNoRows
		}
		return remove(tx, passkeyKind, key.ID)
	})
	return ok(), err
}

func (s *Server) passkeyRegisterOptions(w http.ResponseWriter, r *http.Request) (any, error) {
	p := s.passkeys
	if !p.available(r) {
		return nil, problem(400, "请从 Master 的 HTTPS 地址添加通行密钥")
	}
	var input struct{ Name string }
	if err := read(r, &input); err != nil {
		return nil, err
	}
	input.Name = strings.TrimSpace(input.Name)
	if input.Name == "" || utf8.RuneCountInString(input.Name) > 48 || strings.ContainsFunc(input.Name, unicode.IsControl) {
		return nil, problem(400, "请输入 1–48 个字符的设备名称")
	}
	cookie, _ := r.Cookie("ngp_session")
	sessionHash := hash(cookie.Value)
	user, err := s.sessionUser(r)
	if err != nil {
		return nil, err
	}

	rows, err := list[passkeyRecord](s.db, passkeyKind)
	if err != nil {
		return nil, err
	}
	exclusions := make([]protocol.CredentialDescriptor, 0, len(rows))
	for _, row := range rows {
		if row.owner() == user.ID {
			exclusions = append(exclusions, row.Credential.Descriptor())
		}
	}
	options, session, err := p.auth.BeginRegistration(passkeyUser{id: p.userHandle(user.ID), name: user.Name}, webauthn.WithExclusions(exclusions))
	if err != nil {
		return nil, err
	}
	return options, p.saveFlow(w, r, passkeyFlow{path: passkeyRegisterPath, sessionHash: sessionHash, name: input.Name, session: *session})
}

func (s *Server) passkeyRegisterFinish(w http.ResponseWriter, r *http.Request) (any, error) {
	p := s.passkeys
	if !p.available(r) {
		return nil, problem(400, "请从 Master 的 HTTPS 地址添加通行密钥")
	}
	cookie, _ := r.Cookie("ngp_session")
	sessionHash := hash(cookie.Value)
	owner, err := sessionUserID(s.db, r)
	if err != nil {
		return nil, err
	}
	flow, err := p.consumeFlow(w, r, passkeyRegisterPath, sessionHash)
	if err != nil {
		return nil, err
	}
	r.Body = http.MaxBytesReader(w, r.Body, 256<<10)
	credential, err := p.auth.FinishRegistration(passkeyUser{id: p.userHandle(owner)}, flow.session, r)
	if err != nil {
		return nil, problem(400, "通行密钥注册验证失败，请重试")
	}
	row := passkeyRecord{passkeySummary: passkeySummary{
		ID: hash(string(credential.ID)), Name: flow.name, CreatedAt: time.Now().UTC(),
	}, Credential: *credential, UserID: owner}
	err = transaction(s.db, func(tx *sql.Tx) error {
		if _, err := sessionUserID(tx, r); err != nil {
			return err
		}
		if _, err := load[passkeyRecord](tx, passkeyKind, row.ID); !errors.Is(err, sql.ErrNoRows) {
			if err == nil {
				return problem(409, "此通行密钥已注册")
			}
			return err
		}
		return put(tx, passkeyKind, row.ID, row)
	})
	return row.passkeySummary, err
}

func (s *Server) passkeyLoginOptions(w http.ResponseWriter, r *http.Request) (any, error) {
	started := time.Now()
	p := s.passkeys
	if err := s.checkPasskeyLogin(r); err != nil {
		return nil, err
	}
	rateKey := "passkey-login:" + consoleClientIP(r).String()
	if err := s.allowLoginAttempt(rateKey); err != nil {
		return nil, err
	}
	var active int
	if err := s.db.QueryRow("SELECT 1 FROM objects WHERE kind=? LIMIT 1", passkeyKind).Scan(&active); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, problem(409, "请先登录控制台并添加通行密钥")
		}
		return nil, err
	}
	options, session, err := p.auth.BeginDiscoverableLogin(webauthn.WithUserVerification(protocol.VerificationRequired))
	if err != nil {
		return nil, err
	}
	return options, p.saveFlow(w, r, passkeyFlow{path: passkeyLoginPath, started: started, session: *session})
}

func (s *Server) checkPasskeyLogin(r *http.Request) error {
	if !s.consoleIP.allowed(r) {
		return problem(403, "当前 IP 不在控制台白名单内")
	}
	if !s.passkeys.available(r) {
		return problem(400, "请从 Master 的 HTTPS 地址使用通行密钥")
	}
	return nil
}

func (s *Server) passkeyLoginFinish(w http.ResponseWriter, r *http.Request) (any, error) {
	p := s.passkeys
	if err := s.checkPasskeyLogin(r); err != nil {
		return nil, err
	}
	flow, err := p.consumeFlow(w, r, passkeyLoginPath, "")
	if err != nil {
		return nil, err
	}
	r.Body = http.MaxBytesReader(w, r.Body, 256<<10)
	var previous passkeyRecord
	_, credential, err := p.auth.FinishPasskeyLogin(func(rawID, userHandle []byte) (webauthn.User, error) {
		key, err := load[passkeyRecord](s.db, passkeyKind, hash(string(rawID)))
		if err != nil {
			return nil, err
		}
		expected := p.userHandle(key.owner())
		if !bytes.Equal(expected, userHandle) {
			return nil, errors.New("passkey belongs to another account")
		}
		previous = key
		return passkeyUser{id: expected, credentials: []webauthn.Credential{key.Credential}}, nil
	}, flow.session, r)
	if err != nil || (credential.Authenticator.CloneWarning && !credential.Flags.BackupEligible) {
		return nil, problem(401, "通行密钥验证失败，请重试或使用其他登录方式")
	}
	var username string
	err = s.startSessionAt(w, r, previous.owner(), flow.started, func(tx *sql.Tx) error {
		current, err := load[passkeyRecord](tx, passkeyKind, previous.ID)
		if errors.Is(err, sql.ErrNoRows) {
			return problem(401, "通行密钥已移除")
		}
		if err != nil {
			return err
		}
		if current.Credential.Authenticator.SignCount > credential.Authenticator.SignCount {
			return problem(409, "通行密钥状态已更新，请重新登录")
		}
		user, err := load[consoleUser](tx, consoleUserKind, current.owner())
		if err != nil {
			return err
		}
		username = user.Name
		now := time.Now().UTC()
		current.Credential, current.LastUsedAt = *credential, &now
		return put(tx, passkeyKind, current.ID, current)
	})
	if err != nil {
		return nil, err
	}
	s.clearLoginAttempts("passkey-login:" + consoleClientIP(r).String())
	return map[string]string{"username": username, "version": s.opts.Version}, nil
}
