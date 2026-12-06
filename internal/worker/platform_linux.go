//go:build linux

package worker

import (
	"fmt"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"syscall"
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
