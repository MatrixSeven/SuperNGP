//go:build linux

package worker

import (
	"fmt"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"syscall"

	"golang.org/x/sys/unix"
)

func syncDir(dir string) {
	if d, err := os.Open(dir); err == nil {
		_ = d.Sync()
		_ = d.Close()
	}
}
func lockFile(f *os.File) error { return syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB) }
func detach(cmd *exec.Cmd)      { cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true} }
func hostSample() (busy, total uint64, usedMem, totalMem uint64) {
	stat, _ := os.ReadFile("/proc/stat")
	line, _, _ := strings.Cut(string(stat), "\n")
	fields := strings.Fields(line)
	if len(fields) > 1 {
		for i, n := range fields[1:] {
			if i >= 8 {
				break
			}
			v, _ := strconv.ParseUint(n, 10, 64)
			total += v
			if i != 3 && i != 4 {
				busy += v
			}
		}
	}
	mem, _ := os.ReadFile("/proc/meminfo")
	var avail uint64
	for _, line := range strings.Split(string(mem), "\n") {
		var k string
		var v uint64
		fmt.Sscan(line, &k, &v)
		switch k {
		case "MemTotal:":
			totalMem = v * 1024
		case "MemAvailable:":
			avail = v * 1024
		}
	}
	if totalMem >= avail {
		usedMem = totalMem - avail
	}
	return
}
func processAlive(pid int) bool {
	err := syscall.Kill(pid, 0)
	return err == nil || err == syscall.EPERM
}

// Nginx checks the entire path on each static file open with disable_symlinks.
func validateStaticTree(string) error { return nil }

// Birth time distinguishes reused inodes on filesystems that provide it.
func fileIdentity(f *os.File) (string, int64, error) {
	var st unix.Statx_t
	if err := unix.Statx(int(f.Fd()), "", unix.AT_EMPTY_PATH, unix.STATX_BASIC_STATS|unix.STATX_BTIME, &st); err == nil {
		return fmt.Sprintf("%x:%x:%x:%d:%d", st.Dev_major, st.Dev_minor, st.Ino, st.Btime.Sec, st.Btime.Nsec), int64(st.Size), nil
	}
	info, err := f.Stat()
	if err != nil {
		return "", 0, err
	}
	raw := info.Sys().(*syscall.Stat_t)
	return fmt.Sprintf("%x:%x", raw.Dev, raw.Ino), info.Size(), nil
}
