package master

import (
	"bytes"
	"context"
	"crypto/subtle"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"golang.org/x/crypto/bcrypt"
)

type Options struct {
	RestoreID    string
	Wechat       WechatConfig
	DataDir      string
	ArtifactsDir string
	PublicURL    string
	Username     string
	Password     string
	Version      string
	UI           http.Handler
}
type Server struct {
	wechat             *wechatLogin
	passkeys           *passkeyService
	db                 *sql.DB
	opts               Options
	mux                *http.ServeMux
	ctx                context.Context
	cancel             context.CancelFunc
	wg                 sync.WaitGroup
	loginMu            sync.Mutex
	attempts           map[string]attempt
	logMu              sync.Mutex
	logs               map[string]*logJob
	nodeMu             sync.Mutex
	watch              map[string]chan struct{}
	dnsMu              sync.Mutex
	issueMu            sync.Mutex
	issuing            map[string]bool
	deliveryWake       chan struct{}
	maintenanceStarted time.Time
	deltas             releaseDeltaCache
	geoIP              geoIPStore
	consoleIP          consoleIPStore
}
type attempt struct {
	count int
	reset time.Time
}
type administrator struct {
	Username string
	Hash     []byte
}
type handler func(http.ResponseWriter, *http.Request) (any, error)

func New(opts Options) (*Server, error) {
	if opts.DataDir == "" {
		return nil, errors.New("missing data directory")
	}
	if opts.PublicURL != "" {
		u, err := url.Parse(opts.PublicURL)
		if err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") || u.User != nil || u.RawQuery != "" || u.Fragment != "" || strings.Trim(u.Path, "/") != "" {
			return nil, errors.New("public URL must be an http(s) origin")
		}
		opts.PublicURL = strings.TrimRight(opts.PublicURL, "/")
	}
	if opts.Username == "" {
		opts.Username = "admin"
	}
	if opts.ArtifactsDir == "" {
		opts.ArtifactsDir = "bin"
	}
	wechat, err := newWechatLogin(opts.Wechat)
	if err != nil {
		return nil, err
	}
	db, err := openStore(opts.DataDir)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithCancel(context.Background())
	s := &Server{wechat: wechat, db: db, opts: opts, mux: http.NewServeMux(), ctx: ctx, cancel: cancel, attempts: map[string]attempt{}, logs: map[string]*logJob{}, watch: map[string]chan struct{}{}, issuing: map[string]bool{}}
	s.deliveryWake = make(chan struct{}, 1)
	if err := s.bootstrap(); err != nil {
		cancel()
		db.Close()
		return nil, err
	}
	if s.passkeys, err = newPasskeyService(db, opts.PublicURL); err != nil {
		cancel()
		db.Close()
		return nil, err
	}
	if err := s.beginRestore(opts.RestoreID); err != nil {
		cancel()
		db.Close()
		return nil, err
	}
	if err := s.loadConsoleIP(); err != nil {
		cancel()
		db.Close()
		return nil, err
	}
	s.opts.Password = ""
	s.loadGeoIP()
	s.routes()
	s.startBackground()
	s.startNotificationOutbox()
	return s, nil
}
func (s *Server) Close() error {
	s.cancel()
	s.wg.Wait()
	s.geoIP.close()
	return s.db.Close()
}
func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) { s.mux.ServeHTTP(w, r) }
func (s *Server) bootstrap() error {
	_, err := load[administrator](s.db, "system", "admin")
	if err == nil {
		return nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	password := s.opts.Password
	generated := password == ""
	if generated {
		password = secret(24)
	}
	if len(password) < 10 || len(password) > 72 {
		return errors.New("initial admin password must have 10 to 72 bytes")
	}
	digest, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.DefaultCost)
	if err != nil {
		return err
	}
	if generated {
		path := filepath.Join(s.opts.DataDir, "initial-admin-password")
		// A crash before the first commit may leave the generated password here.
		file, err := os.OpenFile(path, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0600)
		if err != nil {
			return err
		}
		if _, err = file.WriteString(password + "\n"); err != nil {
			file.Close()
			return err
		}
		if err = file.Close(); err != nil {
			return err
		}
	}
	return put(s.db, "system", "admin", administrator{s.opts.Username, digest})
}
func (s *Server) routes() {
	s.route("GET /healthz", false, func(http.ResponseWriter, *http.Request) (any, error) {
		return map[string]any{"status": "ok", "version": s.opts.Version}, nil
	})
	s.route("GET /readyz", false, func(_ http.ResponseWriter, r *http.Request) (any, error) {
		ctx, cancel := context.WithTimeout(r.Context(), time.Second)
		defer cancel()
		var ready int
		if err := s.db.QueryRowContext(ctx, "SELECT 1 FROM objects WHERE kind='system' AND id='admin'").Scan(&ready); err != nil {
			return nil, problem(503, "Master 数据库暂未就绪")
		}
		return map[string]string{"status": "ready"}, nil
	})
	s.route("POST /api/login", false, s.login)
	s.consoleIPRoutes()
	s.route("POST /api/logout", true, s.logout)
	s.route("GET /api/session", true, func(http.ResponseWriter, *http.Request) (any, error) {
		a, e := load[administrator](s.db, "system", "admin")
		return map[string]any{"username": a.Username, "version": s.opts.Version}, e
	})
	s.accountRoutes()
	s.passkeyRoutes()
	s.nodeRoutes()
	s.configRoutes()
	s.tagRoutes()
	s.observationRoutes()
	s.geoIPRoutes()
	s.certificateRoutes()
	s.sslMonitorRoutes()
	s.wechatRoutes()
	s.releaseRoutes()
	s.mux.HandleFunc("/api/", func(w http.ResponseWriter, r *http.Request) {
		send(w, r, 404, map[string]string{"error": "API 路径不存在"})
	})
	if s.opts.UI != nil {
		s.mux.Handle("/", s.opts.UI)
	}
}
func (s *Server) route(pattern string, admin bool, fn handler) {
	s.mux.HandleFunc(pattern, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		if (admin || pattern == "POST /api/login") && !s.consoleIP.allowed(r) {
			send(w, r, 403, map[string]string{"error": "当前 IP 不在控制台白名单内"})
			return
		}
		if r.Method != "GET" && r.Method != "HEAD" {
			if origin := r.Header.Get("Origin"); origin != "" {
				want := s.baseURL(r)
				if origin != want {
					send(w, r, 403, map[string]string{"error": "请求来源不匹配"})
					return
				}
			}
		}
		if admin && !s.authenticated(r) {
			send(w, r, 401, map[string]string{"error": "请先登录"})
			return
		}
		out, err := fn(w, r)
		if err != nil {
			code, msg := statusOf(err)
			if code == 500 {
				log.Printf("master: %s %s: %v", r.Method, r.URL.Path, err)
			}
			send(w, r, code, map[string]string{"error": msg})
			return
		}
		if out != nil {
			send(w, r, 200, out)
		}
	})
}
func read(r *http.Request, out any) error {
	limited := &io.LimitedReader{R: r.Body, N: (4 << 20) + 1}
	d := json.NewDecoder(limited)
	if err := d.Decode(out); err != nil {
		return problem(400, "无效 JSON 请求")
	}
	if err := d.Decode(&struct{}{}); err != io.EOF || limited.N == 0 {
		return problem(400, "请求包含多余内容")
	}
	return nil
}
func (s *Server) baseURL(r *http.Request) string {
	if s.opts.PublicURL != "" {
		return s.opts.PublicURL
	}
	scheme := "http"
	if r.TLS != nil {
		scheme = "https"
	}
	return scheme + "://" + r.Host
}
func (s *Server) authenticated(r *http.Request) bool {
	c, err := r.Cookie("ngp_session")
	if err != nil || len(c.Value) != 43 {
		return false
	}
	var one int
	return s.db.QueryRow("SELECT 1 FROM sessions WHERE hash=? AND expires>?", hash(c.Value), time.Now().Unix()).Scan(&one) == nil
}
func (s *Server) login(w http.ResponseWriter, r *http.Request) (any, error) {
	var input struct{ Username, Password string }
	if err := read(r, &input); err != nil {
		return nil, err
	}
	host, _, _ := net.SplitHostPort(r.RemoteAddr)
	if err := s.allowLoginAttempt(host); err != nil {
		return nil, err
	}
	admin, err := load[administrator](s.db, "system", "admin")
	if err != nil {
		return nil, err
	}
	pw := bcrypt.CompareHashAndPassword(admin.Hash, []byte(input.Password))
	if subtle.ConstantTimeCompare([]byte(admin.Username), []byte(input.Username)) != 1 || pw != nil {
		return nil, problem(401, "用户名或密码错误")
	}
	s.clearLoginAttempts(host)
	if err := s.startSession(w, r, admin.Hash); err != nil {
		return nil, err
	}
	return map[string]any{"username": admin.Username, "version": s.opts.Version}, nil
}

func (s *Server) allowLoginAttempt(key string) error {
	now := time.Now()
	s.loginMu.Lock()
	defer s.loginMu.Unlock()
	a := s.attempts[key]
	if !a.reset.After(now) {
		a = attempt{reset: now.Add(time.Minute)}
	}
	if a.count >= 10 {
		return problem(429, "登录尝试过多，请稍后重试")
	}
	if len(s.attempts) > 2048 {
		for h, v := range s.attempts {
			if !v.reset.After(now) {
				delete(s.attempts, h)
			}
		}
		if len(s.attempts) > 2048 && a.count == 0 {
			return problem(429, "登录繁忙")
		}
	}
	a.count++
	s.attempts[key] = a
	return nil
}

func (s *Server) clearLoginAttempts(key string) {
	s.loginMu.Lock()
	delete(s.attempts, key)
	s.loginMu.Unlock()
}

// startSession is shared by password and allowlisted WeChat login.
func (s *Server) startSession(w http.ResponseWriter, r *http.Request, verifiedPasswordHash []byte) error {
	return s.startSessionVerified(w, r, func(tx *sql.Tx) error {
		if verifiedPasswordHash == nil {
			return nil
		}
		admin, err := load[administrator](tx, "system", "admin")
		if err != nil {
			return err
		}
		if !bytes.Equal(admin.Hash, verifiedPasswordHash) {
			return problem(401, "管理员密码已变更，请重新登录")
		}
		return nil
	})
}

func (s *Server) startSessionVerified(w http.ResponseWriter, r *http.Request, verify func(*sql.Tx) error) error {
	now := time.Now()
	token := secret(32)
	exp := now.Add(12 * time.Hour)
	if err := transaction(s.db, func(tx *sql.Tx) error {
		if err := verify(tx); err != nil {
			return err
		}
		if _, err := tx.Exec("DELETE FROM sessions WHERE expires<=?", now.Unix()); err != nil {
			return err
		}
		_, err := tx.Exec("INSERT INTO sessions(hash,expires) VALUES(?,?)", hash(token), exp.Unix())
		return err
	}); err != nil {
		return err
	}
	http.SetCookie(w, &http.Cookie{Name: "ngp_session", Value: token, Path: "/", HttpOnly: true, Secure: strings.HasPrefix(s.baseURL(r), "https://"), SameSite: http.SameSiteStrictMode, Expires: exp})
	return nil
}
func (s *Server) logout(w http.ResponseWriter, r *http.Request) (any, error) {
	c, _ := r.Cookie("ngp_session")
	if _, err := s.db.Exec("DELETE FROM sessions WHERE hash=?", hash(c.Value)); err != nil {
		return nil, err
	}
	http.SetCookie(w, &http.Cookie{Name: "ngp_session", Value: "", Path: "/", HttpOnly: true, MaxAge: -1, SameSite: http.SameSiteStrictMode})
	return map[string]bool{"ok": true}, nil
}
