//go:build windows

package worker

import (
	"golang.org/x/sys/windows"
	"os"
	"os/exec"
	"syscall"
	"unsafe"
)

func syncDir(string) {}
func lockFile(f *os.File) error {
	return windows.LockFileEx(windows.Handle(f.Fd()), windows.LOCKFILE_EXCLUSIVE_LOCK|windows.LOCKFILE_FAIL_IMMEDIATELY, 0, 1, 0, &windows.Overlapped{})
}
func detach(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: windows.CREATE_NEW_PROCESS_GROUP, HideWindow: true}
}
func hostSample() (busy, total uint64, usedMem, totalMem uint64) {
	dll := windows.NewLazySystemDLL("kernel32.dll")
	var idle, kernel, user windows.Filetime
	ok, _, _ := dll.NewProc("GetSystemTimes").Call(uintptr(unsafe.Pointer(&idle)), uintptr(unsafe.Pointer(&kernel)), uintptr(unsafe.Pointer(&user)))
	ft := func(t windows.Filetime) uint64 { return uint64(t.HighDateTime)<<32 | uint64(t.LowDateTime) }
	if ok != 0 {
		total = ft(kernel) + ft(user)
		busy = total - ft(idle)
	}
	var mem struct {
		Length, Load                                                               uint32
		Total, Available, Page, PageAvailable, Virtual, VirtualAvailable, Extended uint64
	}
	mem.Length = uint32(unsafe.Sizeof(mem))
	ok, _, _ = dll.NewProc("GlobalMemoryStatusEx").Call(uintptr(unsafe.Pointer(&mem)))
	if ok != 0 {
		totalMem = mem.Total
		usedMem = totalMem - mem.Available
	}
	return
}
func processAlive(pid int) bool {
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, uint32(pid))
	if err != nil {
		return err == windows.ERROR_ACCESS_DENIED
	}
	defer windows.CloseHandle(h)
	var code uint32
	return windows.GetExitCodeProcess(h, &code) == nil && code == 259
}
