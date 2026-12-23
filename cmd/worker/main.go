package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"

	"super-ngp/internal/worker"
)

var version = "dev"

func defaultDir() string {
	home, err := os.UserConfigDir()
	if err != nil {
		return "super-ngp-worker-data"
	}
	return filepath.Join(home, "super-ngp", "worker")
}
func main() {
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	if err := run(ctx, os.Args[1:]); err != nil {
		if errors.Is(err, worker.ErrUpgrade) {
			os.Exit(worker.UpgradeExit)
		}
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
func run(ctx context.Context, args []string) error {
	if len(args) == 0 {
		return errors.New("usage: super-ngp-worker join|rejoin|run|container|install-service|uninstall|version")
	}
	if args[0] == "version" || args[0] == "--version" {
		fmt.Println(version)
		return nil
	}
	f := flag.NewFlagSet(args[0], flag.ContinueOnError)
	base := defaultDir()
	if args[0] == "container" {
		base = "/data"
	}
	dir := f.String("data-dir", base, "private directory for identity, certificates and managed nginx")
	switch args[0] {
	case "container":
		allowHTTP := f.Bool("allow-http", false, "allow HTTP to a non-loopback Master")
		if err := f.Parse(args[1:]); err != nil {
			return err
		}
		if f.NArg() != 0 {
			return errors.New("unexpected container arguments")
		}
		token := os.Getenv("NGP_JOIN_TOKEN")
		_ = os.Unsetenv("NGP_JOIN_TOKEN") // Don't pass enrollment credentials to Nginx.
		return worker.Container(ctx, worker.LocalOptions{
			DataDir: *dir, Master: os.Getenv("NGP_MASTER"), Token: token, Version: version, AllowHTTP: *allowHTTP,
			Nginx:    "/usr/local/bin/nginx",
			Progress: func(msg string) { fmt.Fprintln(os.Stderr, msg) },
		}, os.Getenv("NGP_JOIN_TOKEN_FILE"))
	case "uninstall":
		node := f.String("expect-node", "", "machine ID shown in the Master removal dialog")
		launcher := f.String("launcher", "", "path to the installed launcher when running this command from a newer binary")
		foreground := f.Bool("foreground", false, "the agent was run manually and is already stopped")
		if err := f.Parse(args[1:]); err != nil {
			return err
		}
		if f.NArg() != 0 {
			return errors.New("unexpected uninstall arguments")
		}
		return uninstall(ctx, *dir, *node, *launcher, *foreground)
	case "rejoin":
		token := f.String("token", "", "one-time registration token for the original node")
		if err := f.Parse(args[1:]); err != nil {
			return err
		}
		if f.NArg() != 0 {
			return errors.New("rejoin accepts only --data-dir and --token")
		}
		if err := worker.Rejoin(ctx, *dir, *token, version); err != nil {
			return err
		}
		fmt.Println("Original Worker credentials updated. Start the existing Worker service.")
		return nil
	case "join":
		bindIPv6 := f.String("bind-ipv6", "", "local IPv6 address for dual-stack sites and standalone HTTP-01 challenges")
		logsDir := f.String("logs-dir", "", "absolute local directory for managed access, error, Worker and startup logs")
		bindIP := f.String("bind-ip", "", "local IPv4 address for managed sites and HTTP-01 challenges")
		master := f.String("master", "", "Master URL")
		token := f.String("token", "", "one-time registration token")
		nginx := f.String("nginx", "", "local nginx executable")
		nginxUser := f.String("nginx-user", "", "local Nginx worker account for a root-run Linux installation")
		httpAllowed := f.Bool("allow-http", false, "allow HTTP to a non-loopback Master")
		registerOnly := f.Bool("register-only", false, "enroll and prepare nginx, then exit")
		if err := f.Parse(args[1:]); err != nil {
			return err
		}
		abs, err := filepath.Abs(*dir)
		if err != nil {
			return err
		}
		if err := worker.Join(ctx, worker.LocalOptions{
			DataDir: abs, Master: *master, Token: *token, Version: version, AllowHTTP: *httpAllowed,
			BindIP: *bindIP, BindIPv6: *bindIPv6, LogsDir: *logsDir, Nginx: *nginx, NginxUser: *nginxUser,
			Progress: func(msg string) { fmt.Fprintln(os.Stderr, msg) },
		}); err != nil {
			return err
		}
		fmt.Println("Worker enrolled. Data directory:", abs)
		if *registerOnly {
			return nil
		}
		return worker.Supervise(ctx, abs)
	case "install-service":
		expectNode := f.String("expect-node", "", "require this enrolled node ID")
		expectMaster := f.String("expect-master", "", "require this enrolled Master URL")
		wait := f.Duration("wait-online", 0, "wait for a fresh authenticated sync from the managed service (e.g. 45s)")
		if err := f.Parse(args[1:]); err != nil {
			return err
		}
		if *wait < 0 {
			return errors.New("--wait-online must be a nonnegative duration")
		}
		if f.NArg() != 0 {
			return errors.New("unexpected install-service arguments")
		}
		if err := worker.CheckEnrollment(*dir, *expectNode, *expectMaster); err != nil {
			return err
		}
		var check *worker.OnlineCheck
		if *wait > 0 {
			var err error
			check, err = worker.BeginOnlineCheck(*dir)
			if err != nil {
				return err
			}
			defer check.Close()
		}
		fmt.Fprintln(os.Stderr, "正在安装或启动 Worker 后台服务。")
		if err := installService(ctx, *dir); err != nil {
			return err
		}
		if check == nil {
			return nil
		}
		fmt.Fprintf(os.Stderr, "正在等待后台 Agent 与 Master 同步（最长 %s）。\n", wait.String())
		waitCtx, cancel := context.WithTimeout(ctx, *wait)
		defer cancel()
		if err := check.Wait(waitCtx, servicePID); err != nil {
			return fmt.Errorf("%w。%s", err, serviceHelp())
		}
		fmt.Fprintln(os.Stderr, "Worker 后台服务已运行，Master 已确认本次同步。")
		return nil
	case "run", "agent", "service", "stop-nginx":
		if err := f.Parse(args[1:]); err != nil {
			return err
		}
		switch args[0] {
		case "run":
			return worker.Supervise(ctx, *dir)
		case "agent":
			return worker.Agent(ctx, *dir, version)
		case "service":
			return runService(ctx, *dir)
		default:
			return worker.StopNginx(*dir)
		}
	default:
		return fmt.Errorf("unknown command %q", args[0])
	}
}
