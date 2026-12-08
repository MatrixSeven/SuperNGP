package worker

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"encoding/hex"
	"encoding/pem"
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
	Instance, BindIP, BindIPv6, LogsDir string
	RevisionHighWater                   int64
	Port                                int
	Revision                            int64
	Current, Previous                   string
	LogPolicy                           protocol.LogPolicy
	TLSChecks                           []tlsCheck
	StaticMounts                        []staticMount
	DomainSites                         map[string]string
	ActiveSince                         time.Time
}
type Runtime struct {
	Dir, Binary, Version string
	state                runtimeState
	stub                 bool
	http2                bool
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
	features := []string{"static", "sse", protocol.HTTP01Capability, protocol.BodySizeCapability, protocol.RuntimeLimitsCapability, protocol.RouteTuningCapability, protocol.HTTPPolicyCapability, protocol.LogFollowCapability, protocol.HostMetricsCapability, "revision-high-water"}
	if r.upstreamKeepalive {
		features = append(features, protocol.UpstreamKeepaliveCapability)
	}
	if r.ipAccess {
		features = append(features, protocol.IPAccessCapability)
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
		features = append(features, protocol.LocalIngressCapability)
	}
	features = append(features, protocol.ManagedIngressCapability)
	features = append(features, protocol.DomainStateCapability, protocol.TrafficDetailCapability)
	if r.local().checkIPv6() == nil {
		features = append(features, protocol.IPv6Capability)
	}
	return features
}
func (r *Runtime) local() localConfig {
	return localConfig{
		IPv4: r.state.BindIP, IPv6: r.state.BindIPv6, LogsDir: r.state.LogsDir,
		OS: runtime.GOOS, IngressDir: filepath.Join(r.Dir, "ingress"),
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
	out, err := exec.CommandContext(ctx, binary, "-V").CombinedOutput()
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
	rt.realIP = slices.Contains(flags, "--with-http_realip_module")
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
	cmd := exec.CommandContext(ctx, r.Binary, r.args(config, extra...)...)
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
	cmd := exec.Command(r.Binary, r.args("entry.conf")...)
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
	conf, err := nginxPath(filepath.Join(r.Dir, "revisions", name, "nginx.conf"))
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
	if err := r.activate(r.state.Current, r.state.Revision); err != nil {
		return err
	}
	return probeTLS(r.state.TLSChecks, r.local())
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
	for _, site := range s.Sites {
		if site.Enabled && site.IPv6 {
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
	if err = writeSnapshot(s, dir, r.state.Port, r.state.Instance, r.stub, r.local()); err != nil {
		return err
	}
	if err = r.invoke(filepath.Join(dir, "nginx.conf"), "-t"); err != nil {
		return err
	}
	checks, err := tlsExpectations(s)
	if err != nil {
		return err
	}
	err = r.activate(name, s.Revision)
	if err == nil {
		err = probeTLS(checks, r.local())
	}
	old := r.state
	if err == nil {
		next := old
		next.Revision = s.Revision
		next.Current = name
		next.Previous = old.Current
		next.LogPolicy = s.LogPolicy
		next.TLSChecks = checks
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

type tlsCheck struct {
	HTTP2, IPv6 bool
	Domain      string
	Port        int
	Fingerprint string
}

func tlsExpectations(s protocol.Snapshot) ([]tlsCheck, error) {
	fingerprints := map[string]string{}
	for _, c := range s.Certificates {
		block, _ := pem.Decode([]byte(c.ChainPEM))
		if block == nil {
			return nil, fmt.Errorf("cannot read certificate %s", c.ID)
		}
		digest := sha256.Sum256(block.Bytes)
		fingerprints[c.ID] = hex.EncodeToString(digest[:])
	}
	var out []tlsCheck
	for _, site := range s.Sites {
		if !site.Enabled || site.HTTPSPort == 0 {
			continue
		}
		for _, domain := range site.Domains {
			out = append(out, tlsCheck{HTTP2: site.HTTP2, IPv6: site.IPv6, Domain: strings.Replace(domain, "*.", "ngp-probe.", 1), Port: site.HTTPSPort, Fingerprint: fingerprints[site.CertificateID]})
		}
	}
	return out, nil
}
func probeTLS(checks []tlsCheck, local localConfig) error {
	bindIP := local.IPv4
	if bindIP == "" || bindIP == "0.0.0.0" {
		bindIP = "127.0.0.1"
	}
	for _, check := range checks {
		// Imported private CA chains are supported. Pin the exact deployed leaf
		// and verify the SNI hostname, including when restoring a previous release.
		conf := &tls.Config{ServerName: check.Domain, MinVersion: tls.VersionTLS12, InsecureSkipVerify: true, VerifyConnection: func(c tls.ConnectionState) error {
			if check.HTTP2 && c.NegotiatedProtocol != "h2" {
				return fmt.Errorf("HTTP/2 ALPN negotiated %q", c.NegotiatedProtocol)
			}
			if len(c.PeerCertificates) == 0 {
				return errors.New("server returned no certificate")
			}
			leaf := c.PeerCertificates[0]
			hash := sha256.Sum256(leaf.Raw)
			if hex.EncodeToString(hash[:]) != check.Fingerprint {
				return errors.New("served certificate differs from snapshot")
			}
			return leaf.VerifyHostname(check.Domain)
		}}
		if check.HTTP2 {
			conf.NextProtos = []string{"h2", "http/1.1"}
		}
		dialer := &tls.Dialer{Config: conf, NetDialer: &net.Dialer{Timeout: 2 * time.Second}}
		addresses := []string{bindIP}
		if check.IPv6 {
			addr := local.ipv6()
			if addr == "::" {
				addr = "::1"
			}
			addresses = append(addresses, addr)
		}
		for _, addr := range addresses {
			if err := waitForTLS(dialer, net.JoinHostPort(addr, strconv.Itoa(check.Port))); err != nil {
				return fmt.Errorf("SNI probe %s via %s: %w", check.Domain, addr, err)
			}
		}
	}
	return nil
}

func waitForTLS(dialer *tls.Dialer, address string) error {
	// After reload, the revision probe can reach the new worker while another
	// Nginx worker still accepts TLS connections with the previous certificate.
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	ticker := time.NewTicker(80 * time.Millisecond)
	defer ticker.Stop()
	for {
		conn, err := dialer.DialContext(ctx, "tcp", address)
		if err == nil {
			_ = conn.Close()
			return nil
		}
		select {
		case <-ctx.Done():
			return err
		case <-ticker.C:
		}
	}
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
