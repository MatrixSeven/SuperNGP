package worker

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"super-ngp/internal/protocol"
)

type runtimeState struct {
	RulesBase                           string `json:",omitempty"`
	Instance, BindIP, BindIPv6, LogsDir string
	NginxUser                           string `json:",omitempty"`
	RevisionHighWater                   int64
	Port                                int
	Revision                            int64
	Current, Previous                   string
	LogPolicy                           protocol.LogPolicy
	StaticMounts                        []staticMount
	DomainSites                         map[string]string
	ActiveSince                         time.Time
}
type Runtime struct {
	fetchNetwork         func(string, string) error
	autoBan              *protocol.AutoBanPolicy
	stream               streamSupport
	Dir, Binary, Version string
	state                runtimeState
	stub                 bool
	http2                bool
	originTLS            bool
	rateLimit            bool
	realIP               bool
	ipAccess             bool
	accessControl        bool
	upstreamKeepalive    bool
	client               *http.Client
	probeRequests        *atomic.Int64
}

func newID() (string, error) {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	return hex.EncodeToString(b[:]), nil
}
func nginxVersionAtLeast(version string, major, minor, patch int) bool {
	family, number, _ := strings.Cut(version, "/")
	if family != "nginx" && family != "openresty" {
		return false
	}
	var a, b, c int
	if _, err := fmt.Sscanf(number, "%d.%d.%d", &a, &b, &c); err != nil {
		return false
	}
	return a > major || a == major && (b > minor || b == minor && c >= patch)
}

func supportsHTTP2(version, build string) bool {
	if !nginxVersionAtLeast(version, 1, 25, 1) {
		return false
	}
	for _, flag := range strings.Fields(build) {
		if flag == "--with-http_v2_module" {
			return true
		}
	}
	return false
}
func (r *Runtime) capabilities() []string {
	features := []string{protocol.ProtectionCapability, "static", "sse", protocol.HTTP01Capability, protocol.IPCertificateCapability, protocol.BodySizeCapability, protocol.RuntimeLimitsCapability, protocol.HTTPExtraCapability, protocol.RouteTuningCapability, protocol.HTTPPolicyCapability, protocol.LogFollowCapability, protocol.LogPageCapability, protocol.LogSeekCapability, protocol.LogStructuredCapability, protocol.HostMetricsCapability, "revision-high-water"}
	if r.rateLimit {
		features = append(features, protocol.RateLimitCapability)
	}
	if r.stream.tcp {
		features = append(features, protocol.StreamTCP)
	}
	if r.stream.udp {
		features = append(features, protocol.StreamUDP)
	}
	if r.upstreamKeepalive {
		features = append(features, protocol.UpstreamKeepaliveCapability)
	}
	if r.ipAccess {
		features = append(features, protocol.IPAccessCapability, protocol.IPBlacklistCapability, protocol.GeoDropCapability, protocol.AutoBanCapability, protocol.AutoBanScopeCapability, protocol.ScanCapability)
	}
	if r.accessControl {
		features = append(features, protocol.AccessControlCapability)
	}
	if r.realIP {
		features = append(features, protocol.IPRealCapability)
	}
	if r.http2 {
		features = append(features, "http2")
	}
	if runtime.GOOS == "linux" {
		features = append(features, protocol.LocalIngressCapability, protocol.NginxUpgradeCapability, protocol.OpenRestyUpgradeCapability)
		if r.dynamic() {
			features = append(features, protocol.DynamicBanCapability)
		}
	}
	features = append(features, protocol.ManagedIngressCapability, protocol.ServerNameRoutingCapability)
	features = append(features, protocol.DomainStateCapability, protocol.TrafficDetailCapability)
	features = append(features, protocol.UpstreamProbeCapability)
	if r.originTLS {
		features = append(features, protocol.OriginTLSCapability)
	}
	if r.local().checkIPv6() == nil {
		features = append(features, protocol.IPv6Capability, protocol.HTTPIPv6Capability)
	}
	return features
}
func (r *Runtime) local() localConfig {
	return localConfig{
		streamModule: r.stream.module,
		IPv4:         r.state.BindIP, IPv6: r.state.BindIPv6, LogsDir: r.state.LogsDir,
		OS: runtime.GOOS, IngressDir: filepath.Join(r.Dir, "ingress"), NginxUser: r.state.NginxUser,
	}
}
func (r *Runtime) recordRevision(rev int64) error {
	if rev <= max(r.state.Revision, r.state.RevisionHighWater) {
		return nil
	}
	next := r.state
	next.RevisionHighWater = rev
	if err := writeJSON(filepath.Join(r.Dir, "state.json"), next); err != nil {
		return err
	}
	r.state = next
	return nil
}
func openRuntime(dataDir, binary string) (*Runtime, error) {
	dir, err := filepath.Abs(filepath.Join(dataDir, "nginx"))
	if err != nil {
		return nil, err
	}
	for _, d := range []string{"logs", "temp", "revisions"} {
		if err := os.MkdirAll(filepath.Join(dir, d), 0700); err != nil {
			return nil, err
		}
	}
	binary, err = resolveNginx(dataDir, binary)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	out, err := nginxCmd(exec.CommandContext(ctx, binary, "-V")).CombinedOutput()
	if err != nil {
		return nil, fmt.Errorf("nginx -V: %w: %s", err, out)
	}
	line, _, _ := strings.Cut(string(out), "\n")
	version, ok := strings.CutPrefix(line, "nginx version: ")
	if !ok || !nginxVersionAtLeast(version, 0, 0, 0) {
		return nil, fmt.Errorf("unexpected nginx -V output: %s", line)
	}
	rt := &Runtime{Dir: dir, Binary: binary, Version: version, stub: strings.Contains(string(out), "--with-http_stub_status_module"), client: &http.Client{Timeout: 750 * time.Millisecond, Transport: &http.Transport{DisableKeepAlives: true}, CheckRedirect: noRedirect}, probeRequests: new(atomic.Int64)}
	rt.http2 = supportsHTTP2(rt.Version, string(out))
	flags := strings.Fields(string(out))
	rt.originTLS = nginxVersionAtLeast(rt.Version, 1, 7, 0) && slices.Contains(flags, "--with-http_ssl_module")
	rt.realIP = slices.Contains(flags, "--with-http_realip_module")
	rt.rateLimit = nginxVersionAtLeast(rt.Version, 1, 17, 6) && !slices.Contains(flags, "--without-http_limit_req_module")
	rt.ipAccess = !slices.Contains(flags, "--without-http_geo_module")
	rt.accessControl = rt.ipAccess && !slices.Contains(flags, "--without-http_access_module")
	rt.upstreamKeepalive = nginxVersionAtLeast(rt.Version, 1, 15, 3) && !strings.Contains(string(out), "--without-http_upstream_keepalive_module")
	file := filepath.Join(dir, "state.json")
	if err := readJSON(file, &rt.state); err != nil {
		if !errors.Is(err, os.ErrNotExist) {
			return nil, err
		}
		ln, err := net.Listen("tcp4", "127.0.0.1:0")
		if err != nil {
			return nil, err
		}
		rt.state.Port = ln.Addr().(*net.TCPAddr).Port
		_ = ln.Close()
		rt.state.Instance, err = newID()
		if err != nil {
			return nil, err
		}
		if err := writeJSON(file, &rt.state); err != nil {
			return nil, err
		}
	}
	if !identifier.MatchString(rt.state.Instance) || !checkPort(rt.state.Port) {
		return nil, errors.New("invalid local runtime identity")
	}
	if err := rt.local().validate(); err != nil {
		return nil, err
	}
	if rt.state.LogsDir != "" {
		if _, err := rt.local().logFile("access.log"); err != nil {
			return nil, err
		}
		if err := os.MkdirAll(rt.state.LogsDir, 0700); err != nil {
			return nil, err
		}
	}
	rt.stream = rt.probeStream(flags)
	return rt, nil
}
func noRedirect(_ *http.Request, _ []*http.Request) error { return http.ErrUseLastResponse }
func (r *Runtime) get(path string) (string, error) {
	res, err := r.client.Get(fmt.Sprintf("http://127.0.0.1:%d/%s", r.state.Port, path))
	if err != nil {
		return "", err
	}
	defer res.Body.Close()
	if r.probeRequests != nil {
		r.probeRequests.Add(1)
	}
	if res.StatusCode != 200 {
		return "", fmt.Errorf("probe HTTP %d", res.StatusCode)
	}
	b, err := io.ReadAll(io.LimitReader(res.Body, 4096))
	return string(b), err
}
func (r *Runtime) actual() (int64, bool) {
	s, err := r.get("revision")
	if err != nil {
		return 0, false
	}
	id, rev, ok := strings.Cut(s, " ")
	if !ok || id != r.state.Instance {
		return 0, false
	}
	n, err := strconv.ParseInt(rev, 10, 64)
	return n, err == nil
}
func (r *Runtime) args(config string, extra ...string) []string {
	return append([]string{"-p", filepath.ToSlash(r.Dir) + "/", "-c", filepath.ToSlash(config), "-e", "stderr"}, extra...)
}
func (r *Runtime) invoke(config string, extra ...string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
	defer cancel()
	cmd := nginxCmd(exec.CommandContext(ctx, r.Binary, r.args(config, extra...)...))
	cmd.Dir = r.Dir
	out, err := cmd.CombinedOutput()
	if err != nil {
		if len(out) > 2048 {
			out = out[len(out)-2048:]
		}
		return fmt.Errorf("nginx %s: %w: %s", strings.Join(extra, " "), err, strings.TrimSpace(string(out)))
	}
	return nil
}
func (r *Runtime) start() error {
	// Windows nginx remains in the foreground. Both implementations own their pid file.
	f, err := os.OpenFile(r.logPath("startup"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	defer f.Close()
	cmd := nginxCmd(exec.Command(r.Binary, r.args("entry.conf")...))
	cmd.Dir = r.Dir
	cmd.Stdout = f
	cmd.Stderr = f
	detach(cmd)
	if err = cmd.Start(); err != nil {
		return err
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	select {
	case err := <-done:
		if err != nil {
			return fmt.Errorf("nginx start: %w (see %s)", err, r.logPath("startup"))
		}
	case <-time.After(100 * time.Millisecond):
	}
	return nil
}
func (r *Runtime) switchEntry(name string) error {
	if filepath.Base(name) != name || !identifier.MatchString(name) {
		return errors.New("invalid local revision directory")
	}
	path, err := r.runtimeConfig(name)
	if err != nil {
		return err
	}
	conf, err := nginxPath(path)
	if err != nil {
		return err
	}
	return atomicWrite(filepath.Join(r.Dir, "entry.conf"), []byte("include "+conf+";\n"), 0600)
}
func (r *Runtime) activate(name string, want int64) error {
	if err := r.switchEntry(name); err != nil {
		return err
	}
	rev, own := r.actual()
	if own && rev == want {
		return nil
	}
	var err error
	if own {
		err = r.invoke("entry.conf", "-s", "reload")
	} else {
		// A live PID without the private probe could belong to another process or an
		// already-starting master. Never signal it, or create a second nginx master.
		b, _ := os.ReadFile(filepath.Join(r.Dir, "nginx.pid"))
		if pid, e := strconv.Atoi(strings.TrimSpace(string(b))); e == nil && pid > 0 && processAlive(pid) {
			return fmt.Errorf("nginx pid %d exists but the instance probe did not respond", pid)
		}
		err = r.start()
	}
	if err != nil {
		return err
	}
	deadline := time.Now().Add(6 * time.Second)
	for time.Now().Before(deadline) {
		if rev, ok := r.actual(); ok && rev == want {
			return nil
		}
		time.Sleep(80 * time.Millisecond)
	}
	return fmt.Errorf("nginx revision probe did not return %d", want)
}
func (r *Runtime) recover() error {
	// state.json is the commit point. A crash during activation leaves it pointing
	// at the last version whose virtual hosts and revision probe actually passed.
	if r.state.Current == "" {
		if _, ok := r.actual(); ok {
			if err := r.invoke("entry.conf", "-s", "quit"); err != nil {
				return err
			}
			// Keep candidate files until nginx has stopped accepting new connections.
			deadline := time.Now().Add(5 * time.Second)
			for time.Now().Before(deadline) {
				if _, live := r.actual(); !live {
					return nil
				}
				time.Sleep(50 * time.Millisecond)
			}
			return errors.New("uncommitted nginx is still accepting connections after quit")
		}
		return nil
	}
	if err := r.checkMounts(r.state.StaticMounts); err != nil {
		return err
	}
	return r.activate(r.state.Current, r.state.Revision)
}
func (r *Runtime) Apply(s protocol.Snapshot) error {
	if s.Revision <= 0 || s.Revision < r.state.Revision {
		return errors.New("stale or invalid revision")
	}
	if err := r.recordRevision(s.Revision); err != nil {
		return err
	}
	if s.Revision == r.state.Revision {
		return r.recover()
	}
	for _, stream := range s.Streams {
		if stream.Protocol == "tcp" && !r.stream.tcp || stream.Protocol == "udp" && !r.stream.udp {
			return fmt.Errorf("本机 Nginx 不支持 %s 转发，请检查 stream 模块后重启 Worker", stream.Protocol)
		}
	}
	for _, site := range s.Sites {
		if site.Enabled && site.ListensIPv6() {
			if err := r.local().checkIPv6(); err != nil {
				return err
			}
		}
		if site.Enabled && site.HTTP2 && !r.http2 {
			return errors.New("HTTP/2 requires nginx >= 1.25.1 built with --with-http_v2_module")
		}
	}
	mounts := staticMounts(s)
	profileMounts, err := managedIngressMounts(s, r.local())
	if err != nil {
		return err
	}
	mounts = append(mounts, profileMounts...)
	if err := r.checkMounts(mounts); err != nil {
		return err
	}
	suffix, err := newID()
	if err != nil {
		return err
	}
	name := fmt.Sprintf("r%d-%s", s.Revision, suffix)
	dir := filepath.Join(r.Dir, "revisions", name)
	if err = os.Mkdir(dir, 0700); err != nil {
		return err
	}
	defer func() {
		if r.state.Current != name {
			_ = os.RemoveAll(dir)
		}
	}()
	if err = r.prepareNetworks(s, dir); err != nil {
		return err
	}
	if err = writeSnapshot(s, dir, r.state.Port, r.state.Instance, r.stub, r.local()); err != nil {
		return err
	}
	var base string
	var rules []byte
	if r.dynamic() {
		base, rules, err = r.prepareRules(s, dir)
		if err != nil {
			return err
		}
	}
	if base != "" && base == r.state.RulesBase {
		if err = r.switchEntry(name); err == nil {
			err = r.pushRules(rules, s.Revision)
		}
	} else {
		if err = r.testConfig(name); err != nil {
			return err
		}
		err = r.activate(name, s.Revision)
	}
	old := r.state
	if err == nil {
		next := old
		next.Revision = s.Revision
		next.Current = name
		next.RulesBase = base
		next.Previous = old.Current
		next.LogPolicy = s.LogPolicy
		next.StaticMounts = mounts
		next.ActiveSince = time.Now().UTC().Truncate(time.Second)
		next.DomainSites = map[string]string{}
		for _, site := range s.Sites {
			if !site.Enabled {
				continue
			}
			for _, d := range site.Domains {
				d = strings.ToLower(d)
				old, exists := next.DomainSites[d]
				if exists && old != site.ID {
					next.DomainSites[d] = ""
				} else {
					next.DomainSites[d] = site.ID
				}
			}
		}
		if err = writeJSON(filepath.Join(r.Dir, "state.json"), next); err == nil {
			r.state = next
			if old.Previous != "" && old.Previous != next.Previous && identifier.MatchString(old.Previous) {
				_ = os.RemoveAll(filepath.Join(r.Dir, "revisions", old.Previous))
			}
			return nil
		}
	}
	if rollback := r.recover(); rollback != nil {
		return fmt.Errorf("%w; restore revision %d: %v", err, old.Revision, rollback)
	}
	if old.Current == "" {
		_ = os.Remove(filepath.Join(r.Dir, "entry.conf"))
	}
	return err
}

// StopNginx is a local maintenance command for an already stopped Worker.
func StopNginx(dataDir string) error {
	lock, err := acquire(dataDir, "worker.lock")
	if err != nil {
		return err
	}
	defer lock.Close()
	var id identity
	if err := readJSON(filepath.Join(dataDir, "identity.json"), &id); err != nil {
		return err
	}
	r, err := openRuntime(dataDir, id.Nginx)
	if err != nil {
		return err
	}
	if _, ok := r.actual(); !ok {
		return errors.New("managed nginx is not answering its identity probe")
	}
	return r.invoke("entry.conf", "-s", "quit")
}
