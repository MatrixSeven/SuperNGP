package worker

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

// Only missing candidates and obsolete package URLs warrant a fresh index.
// Authentication and integrity failures must remain errors.
func needsFreshIndex(message string) bool {
	m := strings.ToLower(strings.Join(strings.Fields(message), " "))
	for _, s := range []string{"404 not found", "unable to locate package", "has no installation candidate", "has no candidate", "can't find a source to download"} {
		if strings.Contains(m, s) {
			return true
		}
	}
	return false
}

func runPackageManager(ctx context.Context, manager, dir string, progress func(string), args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, manager, args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "LC_ALL=C")
	cmd.WaitDelay = 2 * time.Second
	type result struct {
		out []byte
		err error
	}
	done := make(chan result, 1)
	go func() { b, e := cmd.CombinedOutput(); done <- result{b, e} }()
	t := time.NewTicker(10 * time.Second)
	defer t.Stop()
	start := time.Now()
	for {
		select {
		case res := <-done:
			if ctx.Err() != nil {
				return "", ctx.Err()
			}
			return strings.TrimSpace(string(res.out)), res.err
		case <-t.C:
			if progress != nil {
				progress(fmt.Sprintf("软件包操作仍在进行，已用 %s。", time.Since(start).Round(time.Second)))
			}
		}
	}
}

func privateAptOptions(dir string) ([]string, error) {
	lists := filepath.Join(dir, "lists")
	if err := os.Mkdir(lists, 0700); err != nil {
		return nil, err
	}
	// -c is parsed after system apt configuration. Keep the distribution's
	// sources, signature trust and proxy settings, and suppress machine-wide
	// cache-refresh hooks while updating this disposable list directory.
	config := filepath.Join(dir, "isolated.conf")
	const hooks = `#clear APT::Update::Pre-Invoke;
#clear APT::Update::Post-Invoke;
#clear APT::Update::Post-Invoke-Success;
`
	if err := os.WriteFile(config, []byte(hooks), 0600); err != nil {
		return nil, err
	}
	return []string{"-c", config, "-o", "Dir::State::lists=" + lists, "-o", "Dir::Cache::pkgcache=", "-o", "Dir::Cache::srcpkgcache=", "-o", "Dir::Cache::archives=" + filepath.Join(dir, "archives"), "-o", "Dir::Log=" + dir, "-o", "Acquire::Languages=none"}, nil
}

func installDebNginx(ctx context.Context, dest string, progress func(string)) error {
	apt, err := exec.LookPath("apt-get")
	if err != nil {
		return errors.New("automatic Linux installation requires Debian/Ubuntu apt indexes")
	}
	dpkg, err := exec.LookPath("dpkg-deb")
	if err != nil {
		return err
	}
	dir, err := os.MkdirTemp("", "ngp-apt-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	trust := []string{"-o", "APT::Get::AllowUnauthenticated=false", "-o", "Acquire::AllowInsecureRepositories=false", "-o", "Acquire::AllowDowngradeToInsecureRepositories=false"}
	options := trust
	refreshed := false
	var refreshProblem string
	for _, pkg := range []string{"nginx", "nginx-core"} {
		var deb string
		for {
			if progress != nil {
				progress("正在通过 apt 下载并校验 " + pkg + " 软件包。")
			}
			download, err := os.MkdirTemp(dir, pkg+"-")
			if err != nil {
				return err
			}
			out, err := runPackageManager(ctx, apt, download, progress, append(options, "download", pkg)...)
			if err == nil {
				files, _ := filepath.Glob(filepath.Join(download, pkg+"_*.deb"))
				if len(files) != 1 {
					return fmt.Errorf("expected one package for %s", pkg)
				}
				deb = files[0]
				break
			}
			if refreshed || !needsFreshIndex(out) {
				if refreshProblem != "" {
					return fmt.Errorf("apt-get download %s: %w: %s; private index refresh: %s", pkg, err, out, refreshProblem)
				}
				return fmt.Errorf("apt-get download %s: %w: %s", pkg, err, out)
			}
			refreshed = true
			private, err := privateAptOptions(dir)
			if err != nil {
				return err
			}
			options = append(append([]string{}, trust...), private...)
			if progress != nil {
				progress("软件包地址已失效或本机缺少索引，正在临时目录刷新签名索引，完成后重试一次。")
			}
			if out, err = runPackageManager(ctx, apt, dir, progress, append(options, "update")...); err != nil {
				if ctx.Err() != nil {
					return ctx.Err()
				}
				// A separate third-party source can fail after Debian/Ubuntu has
				// already committed valid signed indexes into the private directory.
				if len(out) > 2000 {
					out = out[len(out)-2000:]
				}
				refreshProblem = fmt.Sprintf("%v: %s", err, out)
				if progress != nil {
					progress("部分软件源更新失败，将使用已通过校验的临时索引重试下载。")
				}
			}
		}
		if progress != nil {
			progress("正在解压 " + pkg + " 并检查 Nginx 运行依赖。")
		}
		installed, err := extractDebNginx(ctx, dpkg, deb, filepath.Join(dir, pkg), dest)
		if err != nil {
			return err
		}
		if installed {
			return nil
		}
	}
	return errors.New("nginx executable missing from distribution packages")
}

// Debian versions where nginx is a metapackage may need a second, nginx-core package.
func extractDebNginx(ctx context.Context, dpkg, deb, root, dest string) (bool, error) {
	if out, e := exec.CommandContext(ctx, dpkg, "-x", deb, root).CombinedOutput(); e != nil {
		return false, fmt.Errorf("dpkg-deb: %w: %s", e, out)
	}
	path := filepath.Join(root, "usr", "sbin", "nginx")
	info, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if !info.Mode().IsRegular() || info.Size() <= 0 || info.Size() > maxNginxPackage {
		return false, errors.New("invalid nginx executable in package")
	}
	file, err := os.Open(path)
	if err != nil {
		return false, err
	}
	defer file.Close()
	out, e := exec.CommandContext(ctx, path, "-v").CombinedOutput()
	if e != nil {
		return false, fmt.Errorf("nginx package runtime dependencies: %w: %s", e, out)
	}
	if !strings.HasPrefix(strings.TrimSpace(string(out)), "nginx version: nginx/") {
		return false, errors.New("unexpected nginx -v output from package")
	}
	if err = atomicCopy(dest, file, 0700); err != nil {
		return false, err
	}
	return true, nil
}
