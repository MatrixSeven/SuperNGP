package worker

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"super-ngp/internal/certificates"
	"super-ngp/internal/protocol"
)

type identity struct {
	Master, NodeID, Token, ReleasePublicKey, Nginx string
	PreviousNginx                                  string `json:"previousNginx,omitempty"`
	PreviousNginxVersion                           string `json:"previousNginxVersion,omitempty"`
	NginxAttempt                                   string `json:"nginxAttempt,omitempty"`
	DetachPending                                  bool   `json:",omitempty"`
}
type LocalOptions struct {
	DataDir, Master, Token, Nginx, Version string
	BindIP, BindIPv6, LogsDir, NginxUser   string
	AllowHTTP                              bool
	Progress                               func(string)
}
type api struct {
	id     identity
	client *http.Client
}

func newAPI(id identity) *api {
	return &api{id: id, client: &http.Client{Timeout: 35 * time.Second, CheckRedirect: noRedirect}}
}
func validateMaster(raw string, allowHTTP bool) (string, error) {
	u, err := url.Parse(raw)
	if err != nil {
		return "", err
	}
	if u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return "", errors.New("master must be an http(s) base URL without credentials")
	}
	loop := strings.EqualFold(u.Hostname(), "localhost") || net.ParseIP(u.Hostname()).IsLoopback()
	if u.Scheme != "https" && !(u.Scheme == "http" && (allowHTTP || loop)) {
		return "", errors.New("use HTTPS or explicitly allow private-network HTTP with --allow-http")
	}
	return strings.TrimRight(u.String(), "/"), nil
}

type statusError struct {
	path string
	code int
}

func (e *statusError) Error() string { return fmt.Sprintf("master %s HTTP %d", e.path, e.code) }
func (a *api) post(ctx context.Context, path string, body, result any) error {
	data, err := json.Marshal(body)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, a.id.Master+path, bytes.NewReader(data))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	if a.id.Token != "" {
		req.Header.Set("Authorization", "Bearer "+a.id.Token)
	}
	res, err := a.client.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode != 200 && res.StatusCode != 201 {
		return &statusError{path: path, code: res.StatusCode}
	}
	const maxResponse = 16 << 20
	b, err := io.ReadAll(io.LimitReader(res.Body, maxResponse+1))
	if err != nil {
		return err
	}
	if len(b) > maxResponse {
		return errors.New("master response exceeds size limit")
	}
	return json.Unmarshal(b, result)
}
func acquire(dir, name string) (*os.File, error) {
	if err := os.MkdirAll(dir, 0700); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(filepath.Join(dir, name), os.O_RDWR|os.O_CREATE, 0600)
	if err != nil {
		return nil, err
	}
	if err = lockFile(f); err != nil {
		f.Close()
		return nil, fmt.Errorf("%s already in use: %w", dir, err)
	}
	return f, nil
}
func Join(ctx context.Context, opts LocalOptions) error {
	if opts.Token == "" {
		return errors.New("provide the one-time --token")
	}
	if err := (localConfig{OS: runtime.GOOS, NginxUser: opts.NginxUser}).validateNginxUser(); err != nil {
		return err
	}
	master, err := validateMaster(opts.Master, opts.AllowHTTP)
	if err != nil {
		return err
	}
	lock, err := acquire(opts.DataDir, "worker.lock")
	if err != nil {
		return err
	}
	defer lock.Close()
	idFile := filepath.Join(opts.DataDir, "identity.json")
	if _, err := os.Stat(idFile); err == nil {
		return errors.New("worker already enrolled; use run with this data directory")
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if opts.Progress != nil {
		opts.Progress("正在查找或安装 Nginx，首次安装可能需要下载软件包。")
	}
	opts.Master = master
	binary, err := selectNginx(ctx, opts)
	if err != nil {
		return err
	}
	if opts.Progress != nil {
		opts.Progress("正在验证 Nginx 及本地数据目录。")
	}
	rt, err := openRuntime(opts.DataDir, binary)
	if err != nil {
		return err
	}
	if opts.BindIP != "" {
		ip := net.ParseIP(opts.BindIP)
		if ip == nil || ip.To4() == nil || strings.Contains(opts.BindIP, ":") {
			return errors.New("--bind-ip requires a local IPv4 address")
		}
		ln, err := net.Listen("tcp4", net.JoinHostPort(ip.String(), "0"))
		if err != nil {
			return fmt.Errorf("--bind-ip: %w", err)
		}
		_ = ln.Close()
	}
	rt.state.BindIP, rt.state.BindIPv6, rt.state.LogsDir = opts.BindIP, opts.BindIPv6, opts.LogsDir
	rt.state.NginxUser = opts.NginxUser
	if err := rt.local().validate(); err != nil {
		return err
	}
	if opts.BindIPv6 != "" {
		if err := rt.local().checkIPv6(); err != nil {
			return err
		}
	}
	if opts.LogsDir != "" {
		if _, err := rt.local().logFile("access.log"); err != nil {
			return err
		}
		if err := os.MkdirAll(opts.LogsDir, 0700); err != nil {
			return err
		}
		rt.state.LogsDir, err = filepath.EvalSymlinks(opts.LogsDir)
		if err != nil {
			return err
		}
		if _, err := rt.local().logFile("access.log"); err != nil {
			return err
		}
		probe, err := os.CreateTemp(rt.state.LogsDir, ".worker-log-check-*")
		if err != nil {
			return fmt.Errorf("--logs-dir: %w", err)
		}
		if err := errors.Join(probe.Close(), os.Remove(probe.Name())); err != nil {
			return err
		}
	}
	if err := writeJSON(filepath.Join(rt.Dir, "state.json"), rt.state); err != nil {
		return err
	}
	id := identity{Master: master, Nginx: binary}
	host, err := os.Hostname()
	if err != nil {
		return err
	}
	request := protocol.JoinRequest{Token: opts.Token, Hostname: host, OS: runtime.GOOS, Arch: runtime.GOARCH, Version: opts.Version}
	var joined protocol.JoinResponse
	if opts.Progress != nil {
		opts.Progress("正在向 Master 注册节点。")
	}
	if err = newAPI(id).post(ctx, protocol.JoinPath, request, &joined); err != nil {
		return err
	}
	key, err := base64.StdEncoding.DecodeString(joined.ReleasePublicKey)
	if err != nil || len(key) != ed25519.PublicKeySize || joined.NodeID == "" || joined.Token == "" {
		return errors.New("master returned incomplete identity or invalid release key")
	}
	id.NodeID = joined.NodeID
	id.Token = joined.Token
	id.ReleasePublicKey = joined.ReleasePublicKey
	return writeJSON(idFile, id)
}

var ErrUpgrade = errors.New("switch to staged worker release")

func Agent(ctx context.Context, dataDir, version string) error {
	return runAgent(ctx, dataDir, version, false)
}

func runAgent(ctx context.Context, dataDir, version string, container bool) error {
	lock, err := acquire(dataDir, "worker.lock")
	if err != nil {
		return err
	}
	defer lock.Close()
	var id identity
	if err := readJSON(filepath.Join(dataDir, "identity.json"), &id); err != nil {
		return fmt.Errorf("read enrollment: %w", err)
	}
	r, err := openRuntime(dataDir, id.Nginx)
	if err != nil {
		return err
	}
	if container {
		// A package switch may replace r during the lifetime of this process.
		defer func() { r.shutdownContainer() }()
	}
	client := newAPI(id)
	report := protocol.SyncRequest{NodeID: id.NodeID, Version: version}
	if id.NginxAttempt != "" {
		report.NginxResult = &protocol.UpgradeResult{Attempt: id.NginxAttempt, Status: "applied"}
	}
	var nodeInfoTag string
	compactHeartbeat := false
	refreshRuntime := func() {
		report.DynamicBanTag = ""
		report.NginxVersion, report.NginxPreviousVersion, report.NginxReleaseID = r.Version, id.PreviousNginxVersion, nginxReleaseID(r.Binary)
		report.Capabilities = append(r.capabilities(), protocol.CompactHeartbeatCapability, protocol.DetachCapability)
		if container {
			report.Capabilities = append(report.Capabilities, protocol.DockerCapability)
		}
		nodeInfoTag = protocol.NodeInfoTag(report.Version, report.NginxVersion, report.Capabilities)
		compactHeartbeat = false
	}
	refreshRuntime()
	var upgrade upgradeState
	if !container {
		if err = loadUpgrade(dataDir, &upgrade); err != nil {
			return err
		}
	}
	// Candidate readiness requires the enrolled identity, selected runtime and
	// previous confirmed config to load before the supervisor accepts this binary.
	if err = r.recover(); err != nil {
		if upgrade.Pending != "" {
			return err
		}
		report.ApplyError = err.Error()
		r.note("error", "offline recovery: "+err.Error())
	} else if upgrade.Pending != "" {
		if err := confirmUpgrade(dataDir, version); err != nil {
			return err
		}
	}
	if id.DetachPending || id.Token == "" {
		return r.runDetached(ctx, id)
	}
	jobs := startCertificateJobs(ctx, dataDir, client, certificates.IssueHTTP)
	defer jobs.close()
	metricsCtx, stopMetrics := context.WithCancel(ctx)
	defer stopMetrics()
	meter := startMetrics(metricsCtx)
	var metricAck, lastRetry, lastAttempt time.Time
	var lastNetwork string
	var onlineReceipt onlineRecord
	var download *upgradeDownload
	var updating *nginxUpdate
	var page *logPageRead
	defer func() {
		updating.close()
		if download != nil {
			download.cancel()
		}
	}()
	for ctx.Err() == nil {
		if rev, ok := r.actual(); ok && rev == r.state.Revision {
			report.AppliedRevision = rev
		} else {
			report.AppliedRevision = 0
			if r.state.Revision > 0 && time.Since(lastRetry) > 5*time.Second {
				lastRetry = time.Now()
				if err := r.recover(); err != nil {
					report.ApplyError = err.Error()
				} else {
					report.AppliedRevision = r.state.Revision
					report.ApplyError = ""
				}
			}
		}
		meter.schedule(r, metricAck)
		report.Metrics = meter.head.Load()
		if report.Metrics != nil && report.Metrics.Time.Equal(metricAck) {
			report.Metrics = nil
		}
		if !container {
			if e := loadUpgrade(dataDir, &upgrade); e != nil {
				return e
			}
		}
		report.Upgrade = upgrade.Result
		if download != nil {
			report.Upgrade = &protocol.UpgradeResult{
				ReleaseID: download.release.ID, Attempt: download.attempt, Status: protocol.UpgradeDownloading,
			}
		}
		report.RevisionHighWater = max(r.state.RevisionHighWater, r.state.Revision, report.AttemptedRevision)
		report.ActiveCertificateJob = jobs.activeID()
		if page != nil && page.done.Err() != nil && report.Logs == nil {
			report.Logs = &page.result
			page = nil
		}
		report.ReadingLogPage = page != nil
		select {
		case msg := <-jobs.events:
			r.note("warn", msg)
		default:
		}
		var resp protocol.SyncResponse
		pending := pendingOnlineCheck(dataDir, id.NodeID)
		report.ConfirmOnline = pending.Nonce != "" && (pending.Nonce != onlineReceipt.Nonce || onlineReceipt.Error != "")
		path, payload := protocol.SyncPath, report
		if compactHeartbeat {
			path = protocol.HeartbeatPath
			payload.NodeInfoTag = nodeInfoTag
			payload.Version, payload.NginxVersion, payload.Capabilities = "", "", nil
			payload.NginxReleaseID, payload.NginxPreviousVersion = "", ""
		}
		if page != nil && report.Logs == nil {
			poll, endPoll := page.syncContext(ctx)
			err = client.post(poll, path, payload, &resp)
			endPoll()
			if errors.Is(err, context.Canceled) && page.done.Err() != nil {
				continue
			}
		} else {
			err = client.post(ctx, path, payload, &resp)
		}
		if ctx.Err() != nil {
			return nil
		}
		if compactHeartbeat {
			var status *statusError
			if (err == nil && resp.NeedNodeInfo) || (errors.As(err, &status) && status.code == http.StatusNotFound) {
				// The pending metrics and task receipts are retried in the full sync.
				compactHeartbeat = false
				continue
			}
		}
		if e := reportOnlineCheck(dataDir, pending, err, &onlineReceipt); e != nil {
			r.note("warn", "write service readiness receipt: "+e.Error())
		}
		if err != nil {
			if err.Error() != lastNetwork {
				r.note("warn", err.Error())
				lastNetwork = err.Error()
			}
			if !pause(ctx, 2*time.Second) {
				return nil
			}
			continue
		}
		lastNetwork = ""
		if path == protocol.SyncPath {
			compactHeartbeat = resp.CompactHeartbeat
		}
		if resp.Detach {
			id.DetachPending = true
			if err := writeJSON(filepath.Join(dataDir, "identity.json"), id); err != nil {
				return err
			}
			if download != nil {
				download.cancel()
			}
			jobs.close()
			stopMetrics()
			return r.runDetached(ctx, id)
		}
		if resp.DynamicBans != nil {
			if err := r.syncBans(resp.DynamicBans); err != nil {
				r.note("error", "更新动态封禁失败："+err.Error())
				if !pause(ctx, 2*time.Second) {
					return nil
				}
			} else {
				report.DynamicBanTag = resp.DynamicBans.Tag
			}
		}
		if report.AutoBanTag != resp.AutoBanTag {
			r.autoBan = resp.AutoBan
			report.AutoBanTag = resp.AutoBanTag
		}
		report.Logs = nil
		report.UpstreamResult = nil
		report.NginxResult = nil
		if report.Metrics != nil {
			metricAck = report.Metrics.Time
			// Offer the acknowledgement before the next poll so the metrics
			// goroutine can advance the outbox during the normal poll delay.
			meter.schedule(r, metricAck)
		}
		report.Metrics = nil
		if resp.Snapshot != nil {
			rev := resp.Snapshot.Revision
			if rev != report.AttemptedRevision || time.Since(lastAttempt) > 30*time.Second {
				lastAttempt = time.Now()
				report.AttemptedRevision = rev
				// Bound the total download time, even when the revision uses several lists.
				files, cancel := context.WithTimeout(ctx, 25*time.Second)
				r.fetchNetwork = func(digest, dst string) error { return client.fetchNetwork(files, digest, dst) }
				err := r.Apply(*resp.Snapshot)
				cancel()
				r.fetchNetwork = nil
				if err != nil {
					report.ApplyError = err.Error()
					r.note("error", fmt.Sprintf("apply %d: %s", rev, err))
				} else {
					report.ApplyError = ""
					r.note("info", fmt.Sprintf("applied revision %d", rev))
				}
			} else if report.ApplyError != "" {
				if !pause(ctx, time.Second) {
					return nil
				}
			}
		}
		if resp.CertificateJob != nil {
			jobs.offer(*resp.CertificateJob)
		}
		if resp.UpstreamProbe != nil {
			report.UpstreamResult = probeUpstream(ctx, *resp.UpstreamProbe)
		}
		if query := resp.LogQuery; query != nil {
			if !query.Page {
				logs := r.query(*query)
				report.Logs = &logs
			} else if page == nil {
				local := *r // Keep the log location and service mapping stable during publication.
				page = startLogPageRead(func() protocol.LogResult { return local.query(*query) })
			} else if !pause(ctx, 250*time.Millisecond) {
				// A previous Master may keep offering the job while it is reading.
				return nil
			}
		}
		if container && resp.Release != nil {
			// Older Masters can still offer a binary to an image-managed Worker.
			upgrade.Result = &protocol.UpgradeResult{ReleaseID: resp.Release.ID, Attempt: resp.UpgradeAttempt, Status: "failed", Error: "Docker 接入程序请通过更新镜像升级"}
			resp.Release = nil
		}
		if download != nil && (resp.UpgradeAttempt != download.attempt ||
			resp.Release != nil && resp.Release.ID != download.release.ID) {
			download.cancel()
			download = nil
		}
		if jobs.activeID() == "" && resp.CertificateJob == nil {
			if task := resp.NginxUpgrade; task != nil && download == nil && resp.Release == nil && resp.Snapshot == nil {
				if updating == nil || updating.attempt != task.Attempt {
					updating.close()
					updating = &nginxUpdate{}
				}
				r, report.NginxResult = updating.advance(ctx, client, dataDir, &id, r, task, resp.NginxSnapshot)
				switch report.NginxResult.Status {
				case "applied":
					refreshRuntime()
					updating = nil
				case "failed":
					updating.close()
					updating = nil
				}
			}
			if download == nil && resp.Release != nil && !upgrade.Result.Matches(resp.Release.ID, resp.UpgradeAttempt) {
				download = startUpgradeDownload(ctx, dataDir, client, *resp.Release, resp.UpgradeAttempt)
			}
			if download != nil {
				select {
				case result := <-download.done:
					err := result.err
					if err == nil {
						err = stageUpgrade(dataDir, upgrade, download.release, download.attempt, result.transfer)
					}
					if err == nil {
						return ErrUpgrade
					}
					upgrade.Result = &protocol.UpgradeResult{ReleaseID: download.release.ID, Attempt: download.attempt, Status: "failed", Error: err.Error(), Transfer: result.transfer}
					if err := saveUpgrade(dataDir, upgrade); err != nil {
						return err
					}
					r.note("error", "upgrade: "+upgrade.Result.Error)
					download.cancel()
					download = nil
				default:
				}
			}
		}
		// Supports servers returning an empty response immediately and avoids busy polling.
		if resp.Snapshot == nil && resp.LogQuery == nil && resp.UpstreamProbe == nil {
			delay := 250 * time.Millisecond
			if resp.Release != nil && download != nil || report.NginxResult != nil && report.NginxResult.Status == protocol.UpgradeDownloading {
				// Older Masters continue offering the same release in every response.
				delay = time.Second
			}
			if !pause(ctx, delay) {
				return nil
			}
		}
	}
	return nil
}
func pause(ctx context.Context, d time.Duration) bool {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-t.C:
		return true
	}
}
