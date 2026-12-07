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
		return errors.New("usage: super-ngp-worker join|rejoin|run|install-service|version")
	}
	if args[0] == "version" || args[0] == "--version" {
		fmt.Println(version)
		return nil
	}
	f := flag.NewFlagSet(args[0], flag.ContinueOnError)
	dir := f.String("data-dir", defaultDir(), "private directory for identity, certificates and managed nginx")
	switch args[0] {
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
		httpAllowed := f.Bool("allow-http", false, "allow HTTP to a non-loopback Master")
		registerOnly := f.Bool("register-only", false, "enroll and prepare nginx, then exit")
		if err := f.Parse(args[1:]); err != nil {
			return err
		}
		abs, err := filepath.Abs(*dir)
		if err != nil {
			return err
		}
		if err := worker.Join(ctx, worker.LocalOptions{DataDir: abs, Master: *master, BindIP: *bindIP, BindIPv6: *bindIPv6, LogsDir: *logsDir, Token: *token, Nginx: *nginx, Version: version, AllowHTTP: *httpAllowed}); err != nil {
			return err
		}
		fmt.Println("Worker enrolled. Data directory:", abs)
		if *registerOnly {
			return nil
		}
		return worker.Supervise(ctx, abs)
	case "run", "agent", "service", "install-service", "stop-nginx":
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
		case "install-service":
			return installService(*dir)
		default:
			return worker.StopNginx(*dir)
		}
	default:
		return fmt.Errorf("unknown command %q", args[0])
	}
}
