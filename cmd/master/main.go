package main

import (
	"context"
	"flag"
	"fmt"
	"log"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"super-ngp/internal/master"
	"super-ngp/web"
)

var version = "dev"

func main() {
	if runMaintenance(os.Args[1:]) {
		return
	}
	listen := flag.String("listen", "127.0.0.1:8080", "HTTP(S) listen address or systemd Unix socket")
	data := flag.String("data-dir", "./master-data", "private SQLite, certificate and release directory")
	artifacts := flag.String("artifacts-dir", "./bin", "directory containing worker-OS-ARCH artifacts")
	origin := flag.String("public-url", "", "Master origin used by enrollment commands and the panel")
	username := flag.String("admin-user", "admin", "initial console administrator login and display name")
	tlsCert := flag.String("tls-cert", "", "HTTPS certificate chain")
	tlsKey := flag.String("tls-key", "", "HTTPS private key")
	requireHTTPS := flag.Bool("require-https", false, "require an HTTPS public URL and TLS or a loopback reverse proxy")
	restoreID := flag.String("restore-id", "", "identify a newly restored backup and start Worker reconciliation")
	showVersion := flag.Bool("version", false, "print Master version")
	flag.Usage = func() {
		fmt.Fprintln(flag.CommandLine.Output(), "Usage: master [flags] | master {backup|reset-password} --help")
		flag.PrintDefaults()
	}
	flag.Parse()
	if flag.NArg() != 0 {
		log.Fatal("unexpected positional argument")
	}
	if *showVersion {
		fmt.Println(version)
		return
	}
	if (*tlsCert == "") != (*tlsKey == "") {
		log.Fatal("both --tls-cert and --tls-key are required")
	}
	if *listen == "systemd" && *tlsCert != "" {
		log.Fatal("use TLS at the reverse proxy when listening on a systemd Unix socket")
	}
	if *requireHTTPS {
		if err := validateHTTPS(*listen, *origin, *tlsCert != ""); err != nil {
			log.Fatal(err)
		}
	}
	listener, err := systemdListener(*listen)
	if err != nil {
		log.Fatal(err)
	}
	if listener != nil {
		defer listener.Close()
	}
	wechatOrigin := os.Getenv("NGP_WECHAT_PUBLIC_ORIGIN")
	if wechatOrigin == "" {
		wechatOrigin = *origin
	}
	adminIDs := os.Getenv("NGP_WECHAT_ADMIN_IDS")
	if adminIDs == "" {
		adminIDs = os.Getenv("NGP_WECHAT_ADMIN_ID")
	}
	wc := master.WechatConfig{AppID: os.Getenv("NGP_WECHAT_APP_ID"), AppSecret: os.Getenv("NGP_WECHAT_APP_SECRET"), AdminIDs: adminIDs, Environment: os.Getenv("NGP_WECHAT_ENV"), ProviderURL: os.Getenv("NGP_WECHAT_PROVIDER_URL"), GatewayURL: os.Getenv("NGP_WECHAT_GATEWAY_URL"), Channel: os.Getenv("NGP_WECHAT_CHANNEL"), PublicOrigin: wechatOrigin}
	s, err := master.New(master.Options{
		Wechat: wc, DataDir: *data, ArtifactsDir: *artifacts, PublicURL: *origin, Username: *username,
		Version: version, UI: web.Handler(), RestoreID: *restoreID,
		OnInitialPassword: func(name, password string) {
			fmt.Printf("Super NGP 首次初始化\n管理员帐号: %s\n初始密码: %s\n密码仅显示一次，请登录后在「访问安全」中修改。\n", name, password)
		},
	})
	if err != nil {
		log.Fatal(err)
	}
	defer s.Close()
	server := http.Server{Addr: *listen, Handler: s, ReadHeaderTimeout: 10 * time.Second, ReadTimeout: 5 * time.Minute, IdleTimeout: 90 * time.Second, MaxHeaderBytes: 1 << 20}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	listenerDone := make(chan error, 1)
	log.Printf("Master %s listening on %s", version, *listen)
	go func() {
		if listener != nil {
			listenerDone <- server.Serve(listener)
		} else if *tlsCert != "" {
			listenerDone <- server.ListenAndServeTLS(*tlsCert, *tlsKey)
		} else {
			listenerDone <- server.ListenAndServe()
		}
	}()
	select {
	case err = <-listenerDone:
	case <-ctx.Done():
		closeCtx, cancel := context.WithTimeout(context.Background(), 35*time.Second)
		defer cancel()
		if err := server.Shutdown(closeCtx); err != nil {
			log.Printf("Master shutdown: %v", err)
			_ = server.Close()
		}
		err = <-listenerDone
	}
	if err != nil && err != http.ErrServerClosed {
		log.Fatal(err)
	}
}
