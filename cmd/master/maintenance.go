package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log"
	"net"
	"net/url"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"

	"super-ngp/internal/master"
)

func runMaintenance(args []string) bool {
	if len(args) == 0 || (args[0] != "backup" && args[0] != "reset-password") {
		return false
	}
	cmd := flag.NewFlagSet(args[0], flag.ExitOnError)
	dataDir := cmd.String("data-dir", "./master-data", "existing Master data directory")
	var output, environmentFile string
	if args[0] == "backup" {
		cmd.StringVar(&output, "output", "", "new destination directory")
		cmd.StringVar(&environmentFile, "environment-file", "", "optional deployment environment file to back up")
	} else {
		cmd.Usage = func() {
			fmt.Fprintln(cmd.Output(), "master reset-password [--data-dir DIR]\n生成新的管理员密码，开启密码登录并注销管理员的所有会话。")
			cmd.PrintDefaults()
		}
	}
	_ = cmd.Parse(args[1:])
	if cmd.NArg() != 0 {
		log.Fatal("unexpected argument")
	}
	if args[0] == "reset-password" {
		name, password, err := master.ResetPassword(*dataDir)
		if err != nil {
			log.Fatal(err)
		}
		fmt.Printf("已开启密码登录，管理员的所有会话已注销。\n管理员帐号: %s\n新密码: %s\n密码仅显示一次，请登录后在「访问安全」中修改。\n", name, password)
		return true
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := master.Backup(ctx, *dataDir, output, environmentFile); err != nil {
		log.Fatal(err)
	}
	fmt.Println("Master backup verified:", output)
	return true
}

func validateHTTPS(listen, origin string, nativeTLS bool) error {
	u, err := url.Parse(origin)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" {
		return errors.New("--require-https needs an https:// public URL")
	}
	if nativeTLS || listen == "systemd" {
		return nil
	}
	host, _, err := net.SplitHostPort(listen)
	if err != nil || !strings.EqualFold(host, "localhost") && !net.ParseIP(host).IsLoopback() {
		return errors.New("--require-https needs native TLS or a loopback listener behind a TLS reverse proxy")
	}
	return nil
}

// Accept one socket owned by systemd for a local reverse proxy. The proxy can
// mount the Unix socket without making the Master listen on a bridge or WAN IP.
func systemdListener(address string) (net.Listener, error) {
	if address != "systemd" {
		return nil, nil
	}
	if os.Getenv("LISTEN_PID") != strconv.Itoa(os.Getpid()) || os.Getenv("LISTEN_FDS") != "1" {
		return nil, errors.New("--listen=systemd requires exactly one socket from systemd")
	}
	file := os.NewFile(3, "systemd-listener")
	defer file.Close()
	listener, err := net.FileListener(file)
	if err != nil {
		return nil, err
	}
	if listener.Addr().Network() != "unix" {
		_ = listener.Close()
		return nil, errors.New("--listen=systemd requires a local Unix socket")
	}
	return listener, nil
}
