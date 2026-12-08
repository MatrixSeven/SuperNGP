package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"super-ngp/internal/worker"
)

func uninstall(ctx context.Context, dir, node, launcher string, foreground bool) error {
	dir, err := filepath.Abs(dir)
	if err != nil {
		return err
	}
	if err := worker.CheckUninstall(dir, node); err != nil {
		return err
	}
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	if launcher == "" {
		launcher = exe
	}
	launcher, err = filepath.Abs(launcher)
	if err != nil {
		return err
	}
	unregister := func() error { return nil }
	if !foreground {
		unregister, err = stopInstalledService(ctx, dir, launcher)
		if err != nil {
			return err
		}
	} else if launcher != exe {
		return errors.New("--launcher must match the registered service; omit it for a foreground installation")
	}
	if err := worker.Uninstall(ctx, dir, node, unregister); err != nil {
		return err
	}
	if err := removeLauncher(launcher); err != nil {
		return err
	}
	fmt.Println("本机已停止托管 Nginx 并清理接入服务与数据。请回到 Master 完成移除。")
	return nil
}
