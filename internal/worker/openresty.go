package worker

import (
	"archive/zip"
	"errors"
	"io"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"runtime"
	"strings"
)

func unpackOpenResty(archive, path string) error {
	z, err := zip.OpenReader(archive)
	if err != nil {
		return err
	}
	defer z.Close()
	dir, err := os.MkdirTemp(filepath.Dir(path), ".openresty-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	remaining := int64(maxNginxPackage)
	for _, f := range z.File {
		if !filepath.IsLocal(f.Name) || !f.Mode().IsRegular() || f.UncompressedSize64 > uint64(remaining) {
			return errors.New("无效的 OpenResty 包")
		}
		target := filepath.Join(dir, f.Name)
		if err = os.MkdirAll(filepath.Dir(target), 0700); err != nil {
			return err
		}
		in, err := f.Open()
		if err != nil {
			return err
		}
		b, err := io.ReadAll(io.LimitReader(in, remaining+1))
		in.Close()
		if err != nil {
			return err
		}
		remaining -= int64(len(b))
		mode := os.FileMode(0600)
		if f.Name == "nginx" || f.Name == "runtime/ld.so" {
			mode = 0700
		}
		if err = os.WriteFile(target, b, mode); err != nil {
			return err
		}
	}
	if _, err = os.Stat(filepath.Join(dir, "nginx")); err != nil {
		return err
	}
	if _, err = os.Stat(path); err == nil {
		return nil
	}
	return os.Rename(dir, path)
}

func removeNginxPackage(dir, path string) {
	stale, err := nginxInstallPath(dir, nginxReleaseID(path))
	if err == nil && (path == stale || path == filepath.Join(stale, "nginx")) {
		_ = os.RemoveAll(stale)
	}
}

// Linux reports the explicitly invoked loader as /proc/PID/exe.
// Existing installations without a bundled loader still use the host loader.
func nginxExecutable(binary string) string {
	if runtime.GOOS == "linux" && filepath.Base(binary) == "nginx" && nginxReleaseID(binary) != "" {
		loader := filepath.Join(filepath.Dir(binary), "runtime", "ld.so")
		if _, err := os.Stat(loader); err == nil {
			return loader
		}
	}
	return binary
}

func nginxCmd(cmd *exec.Cmd) *exec.Cmd {
	if runtime.GOOS == "linux" && filepath.Base(cmd.Path) == "nginx" && nginxReleaseID(cmd.Path) != "" {
		base := filepath.Dir(cmd.Path)
		if loader := nginxExecutable(cmd.Path); loader != cmd.Path {
			cmd.Path = loader
			cmd.Args = append([]string{loader, "--inhibit-cache", "--inhibit-rpath", "", "--library-path", base + "/runtime:" + base + "/lib"}, cmd.Args...)
		}
		cmd.Env = append(os.Environ(), "LD_LIBRARY_PATH="+base+"/lib", "LUA_PATH="+base+"/lualib/?.lua", "LUA_CPATH="+base+"/lualib/?.so")
	}
	return cmd
}

func (r *Runtime) dynamic() bool {
	return runtime.GOOS == "linux" && strings.HasPrefix(r.Version, "openresty/") && filepath.Base(r.Binary) == "nginx" && nginxReleaseID(r.Binary) != ""
}

// EL9 defaults to nobody:nobody. Debian provides nobody:nogroup.
func (r *Runtime) openRestyDefaultUser() string {
	if r.dynamic() && os.Geteuid() == 0 {
		if _, err := user.LookupGroup("nogroup"); err == nil {
			return "user nobody nogroup;\n"
		}
	}
	return ""
}
