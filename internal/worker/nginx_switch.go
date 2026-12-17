package worker

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"

	"super-ngp/internal/protocol"
)

// switchNginx receives a verified local package path or the previously selected
// binary. Never replace an executable owned by the system package manager.
func (r *Runtime) switchNginx(dataDir string, id *identity, path, version string, snap *protocol.Snapshot) (*Runtime, error) {
	if runtime.GOOS != "linux" || !filepath.IsAbs(path) || path == r.Binary {
		return nil, errors.New("请指定另一份 Linux Nginx 程序")
	}
	want := protocol.NginxRuntimeVersion(version)
	if version == "" {
		if path != id.PreviousNginx {
			return nil, errors.New("没有可回退的 Nginx 版本")
		}
		want = id.PreviousNginxVersion
	}
	next, err := openRuntime(dataDir, path)
	if err != nil {
		return nil, err
	}
	if next.Version != want {
		return nil, fmt.Errorf("Nginx 版本不符，期望 %s，实际 %s", want, next.Version)
	}
	if version != "" && (!next.stream.tcp || !next.stream.udp || next.stream.module != "") {
		return nil, errors.New("目标 Nginx 未内置可用的 TCP / UDP Stream 模块")
	}
	if next.dynamic() {
		if err := next.probeOpenResty(); err != nil {
			return nil, fmt.Errorf("OpenResty 隔离预检失败，原进程未变更：%w", err)
		}
		if r.state.Current != "" {
			if snap == nil || snap.Revision != r.state.Revision {
				return nil, errors.New("缺少当前版本配置，原进程未变更")
			}
			next.state.RulesBase, _, err = next.prepareRules(*snap, filepath.Join(next.Dir, "revisions", r.state.Current))
			if err != nil {
				return nil, fmt.Errorf("生成动态规则失败，原进程未变更：%w", err)
			}
		}
	}
	next.autoBan, next.probeRequests = r.autoBan, r.probeRequests
	updated := *id
	updated.PreviousNginx, updated.PreviousNginxVersion = r.Binary, r.Version
	updated.Nginx = next.Binary
	live := r.state.Current != ""
	if live {
		if err := next.checkMounts(r.state.StaticMounts); err != nil {
			return nil, err
		}
		// Never drain a runtime with a broken entry point: rollback needs it.
		if r.dynamic() || next.dynamic() {
			if err := r.invoke("entry.conf", "-t"); err != nil {
				return nil, err
			}
			err = next.testConfig(r.state.Current)
		} else {
			err = next.invoke("entry.conf", "-t")
		}
		if err != nil {
			if strings.Contains(err.Error(), "ngx_stream_module") {
				return nil, fmt.Errorf("当前配置依赖的 Stream 模块与目标版本不兼容，原进程未变更：%w", err)
			}
			return nil, fmt.Errorf("目标 Nginx 校验当前配置失败，原进程未变更：%w", err)
		}
		// During a recent reload the old and new workers briefly overlap.
		for deadline := time.Now().Add(2 * time.Second); ; time.Sleep(25 * time.Millisecond) {
			if rev, ok := r.actual(); ok && rev == r.state.Revision {
				break
			}
			if time.Now().After(deadline) {
				return nil, errors.New("无法确认当前受管 Nginx 实例和配置版本")
			}
		}
		if err := r.drainNginx(); err != nil {
			return nil, err
		}
		err = next.recover()
		if err == nil {
			_, err = next.nginxMasterPID()
		}
	}
	if err == nil && next.state.RulesBase != r.state.RulesBase {
		err = writeJSON(filepath.Join(next.Dir, "state.json"), next.state)
	}
	if err == nil {
		err = writeJSON(filepath.Join(dataDir, "identity.json"), updated)
	}
	if err == nil {
		*id = updated
		return next, nil
	}
	if !live {
		return nil, err
	}
	// A candidate may have started even if its readiness check failed.
	if _, pidErr := next.nginxMasterPID(); pidErr == nil {
		if stop := next.drainNginx(); stop != nil {
			return nil, fmt.Errorf("切换失败：%w，停止目标 Nginx 失败：%v", err, stop)
		}
	}
	restore := r.recover()
	if restore == nil {
		_, restore = r.nginxMasterPID()
	}
	if restore != nil {
		return nil, fmt.Errorf("切换失败：%w，恢复原 Nginx 失败：%v", err, restore)
	}
	return nil, fmt.Errorf("切换失败，已恢复原 Nginx：%w", err)
}

// Check the running executable as well as the managed prefix. A version probe
// alone cannot distinguish the old and new masters serving the same revision.
func (r *Runtime) nginxMasterPID() (string, error) {
	raw, err := os.ReadFile(filepath.Join(r.Dir, "nginx.pid"))
	if err != nil {
		return "", err
	}
	pid := strings.TrimSpace(string(raw))
	if n, err := strconv.Atoi(pid); err != nil || n <= 1 {
		return "", errors.New("Nginx 主进程 PID 无效")
	}
	proc := filepath.Join("/proc", pid)
	exe, err := os.Stat(filepath.Join(proc, "exe"))
	if err != nil {
		return "", err
	}
	binary := nginxExecutable(r.Binary)
	desired, err := os.Stat(binary)
	if err != nil || !os.SameFile(exe, desired) {
		return "", errors.New("Nginx 主进程与选定程序不匹配")
	}
	// With an explicit ELF loader /proc/PID/cmdline can show only ld.so.
	// Verify the actual mapped program and the managed working directory.
	if binary != r.Binary {
		cwd, err := os.Readlink(filepath.Join(proc, "cwd"))
		maps, readErr := os.ReadFile(filepath.Join(proc, "maps"))
		if err != nil || readErr != nil || cwd != r.Dir || !bytes.Contains(maps, []byte(" "+r.Binary+"\n")) {
			return "", errors.New("无法确认 OpenResty 主进程和受管目录")
		}
		return pid, nil
	}
	cmd, err := os.ReadFile(filepath.Join(proc, "cmdline"))
	if err != nil || !bytes.Contains(cmd, []byte(" -p "+r.Dir+"/ -c entry.conf")) {
		return "", errors.New("无法确认 Nginx 主进程属于当前受管目录")
	}
	return pid, nil
}

// QUIT lets active connections drain. The old master unlinks its PID file on
// exit, possibly hours later. Move it to a private PID file by reloading just
// that directive before the new master takes ownership of nginx.pid.
func (r *Runtime) drainNginx() (err error) {
	pid, err := r.nginxMasterPID()
	if err != nil {
		return err
	}
	current, err := r.runtimeConfig(r.state.Current)
	if err != nil {
		return err
	}
	conf, err := os.ReadFile(current)
	if err != nil {
		return err
	}
	drain := "drain-" + pid + ".pid"
	replaced := bytes.Replace(conf, []byte("\npid nginx.pid;\n"), []byte("\npid "+drain+";\n"), 1)
	if bytes.Equal(conf, replaced) {
		return errors.New("当前配置缺少受管 PID 指令")
	}
	if err := atomicWrite(filepath.Join(r.Dir, "entry.conf"), replaced, 0600); err != nil {
		return err
	}
	defer func() { err = errors.Join(err, r.switchEntry(r.state.Current)) }()
	if err := r.invoke(current, "-s", "reload"); err != nil {
		return err
	}
	deadline := time.Now().Add(6 * time.Second)
	for {
		if b, _ := os.ReadFile(filepath.Join(r.Dir, drain)); strings.TrimSpace(string(b)) == pid {
			break
		}
		if time.Now().After(deadline) {
			return errors.New("原 Nginx 未确认切换 PID 文件")
		}
		time.Sleep(20 * time.Millisecond)
	}
	if err := r.invoke("entry.conf", "-s", "quit"); err != nil {
		return err
	}
	for time.Now().Before(deadline) {
		if _, live := r.actual(); !live {
			return nil
		}
		time.Sleep(10 * time.Millisecond)
	}
	return errors.New("原 Nginx 未释放监听端口")
}
