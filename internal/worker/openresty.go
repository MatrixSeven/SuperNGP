package worker

import (
	"archive/zip"
	"errors"
	"io"
	"os"
	"os/exec"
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
		if f.Name == "nginx" {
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

func nginxCmd(cmd *exec.Cmd) *exec.Cmd {
	if runtime.GOOS == "linux" && filepath.Base(cmd.Path) == "nginx" && nginxReleaseID(cmd.Path) != "" {
		base := filepath.Dir(cmd.Path)
		cmd.Env = append(os.Environ(), "LD_LIBRARY_PATH="+base+"/lib", "LUA_PATH="+base+"/lualib/?.lua", "LUA_CPATH="+base+"/lualib/?.so")
	}
	return cmd
}

func (r *Runtime) dynamic() bool {
	return runtime.GOOS == "linux" && strings.HasPrefix(r.Version, "openresty/") && filepath.Base(r.Binary) == "nginx" && nginxReleaseID(r.Binary) != ""
}
