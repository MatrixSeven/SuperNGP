package worker

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

func (d linuxRelease) rpmBased() bool {
	for _, id := range strings.Fields(d.id + " " + d.like) {
		switch id {
		case "rocky", "centos", "rhel", "almalinux", "fedora", "ol", "amzn":
			return true
		}
	}
	return false
}

func installRPMNginx(ctx context.Context, distro linuxRelease, progress func(string)) (string, error) {
	var manager string
	for _, name := range []string{"dnf", "dnf5", "yum"} {
		if path, err := exec.LookPath(name); err == nil {
			manager = path
			break
		}
	}
	if manager == "" {
		return "", fmt.Errorf("系统 %s 缺少 dnf 或 yum，无法自动安装 Nginx", distro.id)
	}

	if progress != nil {
		progress(fmt.Sprintf("识别到 %s %s（%s），正在用 %s 安装本机架构的 Nginx。", distro.id, distro.version, runtime.GOARCH, filepath.Base(manager)))
	}
	// Let the distro package manager resolve the native architecture and its
	// runtime dependencies. Worker starts Nginx from its own data directory.
	args := []string{"-y", "--setopt=gpgcheck=1", "--setopt=*.gpgcheck=1", "install", "nginx"}
	command := manager
	if os.Geteuid() != 0 {
		sudo, err := exec.LookPath("sudo")
		if err != nil {
			return "", fmt.Errorf("自动安装 Nginx 需要软件包安装权限，请在 root Shell 中执行接入命令：%w", err)
		}
		command, args = sudo, append([]string{"-n", "--", manager}, args...)
	}
	ctx, cancel := context.WithTimeout(ctx, 4*time.Minute)
	defer cancel()
	out, err := runPackageManager(ctx, command, "", progress, args...)
	if err != nil {
		return "", fmt.Errorf("使用 %s 安装 Nginx 失败，请检查本机软件源和当前账户的软件包安装权限：%w。%s", filepath.Base(manager), err, out)
	}
	path, err := installedNginx("nginx")
	if err != nil {
		return "", fmt.Errorf("%s 安装完成，但未找到可执行的 Nginx：%w", filepath.Base(manager), err)
	}
	return path, nil
}
