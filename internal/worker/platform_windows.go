//go:build windows

package worker

import (
	"fmt"
	"golang.org/x/sys/windows"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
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

// Windows nginx lacks disable_symlinks. Validate existing junctions and other
// reparse points before publishing or restoring an operator-maintained public tree.
func validateStaticTree(root string) error {
	for p := root; ; p = filepath.Dir(p) {
		if err := rejectReparse(p); err != nil {
			return err
		}
		if p == filepath.Dir(p) {
			break
		}
	}
	return filepath.WalkDir(root, func(p string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		return rejectReparse(p)
	})
}
func rejectReparse(p string) error {
	wide, err := windows.UTF16PtrFromString(p)
	if err != nil {
		return err
	}
	flags, err := windows.GetFileAttributes(wide)
	if err != nil {
		return err
	}
	if flags&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0 {
		return fmt.Errorf("a published directory cannot contain junctions or other reparse points: %s", p)
	}
	return nil
}

func fileIdentity(f *os.File) (string, int64, error) {
	var info windows.ByHandleFileInformation
	if err := windows.GetFileInformationByHandle(windows.Handle(f.Fd()), &info); err != nil {
		return "", 0, err
	}
	id := fmt.Sprintf("%x:%x:%x:%x:%x", info.VolumeSerialNumber, info.FileIndexHigh, info.FileIndexLow, info.CreationTime.HighDateTime, info.CreationTime.LowDateTime)
	return id, int64(info.FileSizeHigh)<<32 | int64(info.FileSizeLow), nil
}
