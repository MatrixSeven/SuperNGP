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
	listen := flag.String("listen", "127.0.0.1:8080", "HTTP(S) listen address")
	data := flag.String("data-dir", "./master-data", "private SQLite, certificate and release directory")
	artifacts := flag.String("artifacts-dir", "./bin", "directory containing worker-OS-ARCH artifacts")
	origin := flag.String("public-url", "", "Master origin used by enrollment commands and the panel")
	username := flag.String("admin-user", "admin", "initial administrator username")
	tlsCert := flag.String("tls-cert", "", "HTTPS certificate chain")
	tlsKey := flag.String("tls-key", "", "HTTPS private key")
	showVersion := flag.Bool("version", false, "print Master version")
	flag.Parse()
	if *showVersion {
		fmt.Println(version)
		return
	}
	if (*tlsCert == "") != (*tlsKey == "") {
		log.Fatal("both --tls-cert and --tls-key are required")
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
	s, err := master.New(master.Options{Wechat: wc, DataDir: *data, ArtifactsDir: *artifacts, PublicURL: *origin, Username: *username, Password: os.Getenv("SUPER_NGP_ADMIN_PASSWORD"), Version: version, UI: web.Handler()})
	if err != nil {
		log.Fatal(err)
	}
	defer s.Close()
	server := http.Server{Addr: *listen, Handler: s, ReadHeaderTimeout: 10 * time.Second, ReadTimeout: 5 * time.Minute, IdleTimeout: 90 * time.Second, MaxHeaderBytes: 1 << 20}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	go func() {
		<-ctx.Done()
		closeCtx, cancel := context.WithTimeout(context.Background(), 35*time.Second)
		defer cancel()
		_ = server.Shutdown(closeCtx)
	}()
	log.Printf("Master %s listening on %s", version, *listen)
	if *tlsCert != "" {
		err = server.ListenAndServeTLS(*tlsCert, *tlsKey)
	} else {
		err = server.ListenAndServe()
	}
	if err != nil && err != http.ErrServerClosed {
		log.Fatal(err)
	}
}
