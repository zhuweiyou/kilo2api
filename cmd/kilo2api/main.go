// kilo2api：默认起 HTTP 服务；-stdio 走 JSON-RPC（Vercel 由 Node 薄层拉起）。
package main

import (
	"flag"
	"log"
	"net/http"
	"time"

	"kilo2api/internal/config"
	"kilo2api/internal/httpapi"
	"kilo2api/internal/kilo"
	"kilo2api/internal/rpc"
)

func main() {
	stdio := flag.Bool("stdio", false, "以 stdio JSON-RPC 模式启动（Vercel 上由 Node 薄层拉起）")
	listen := flag.String("listen", "", "监听地址，默认取 PORT（:8080）")
	flag.Parse()

	cfg, err := config.Load()
	if err != nil {
		log.Fatalf("配置错误: %v", err)
	}
	service, err := kilo.NewService(cfg)
	if err != nil {
		log.Fatalf("初始化失败: %v", err)
	}

	if *stdio {
		log.Printf("kilo2api (stdio rpc) v%s upstream=%s timeout=%s", config.Version, cfg.BaseURL, cfg.Timeout)
		if err := rpc.New(cfg, service).ServeStdio(); err != nil {
			log.Fatal(err)
		}
		return
	}

	addr := *listen
	if addr == "" {
		addr = ":" + cfg.Port
	}
	server := &http.Server{
		Addr:              addr,
		Handler:           httpapi.New(cfg, service),
		ReadHeaderTimeout: 15 * time.Second,
	}
	log.Printf("kilo2api (http) v%s listening on %s upstream=%s timeout=%s proxy=%t", config.Version, addr, cfg.BaseURL, cfg.Timeout, cfg.ProxyURL != "")
	if err := server.ListenAndServe(); err != nil && err != http.ErrServerClosed {
		log.Fatal(err)
	}
}
