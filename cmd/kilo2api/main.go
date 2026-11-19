// kilo2api：默认起 HTTP 服务；-stdio 走 JSON-RPC（Vercel 由 Node 薄层拉起）。
package main

import (
	"context"
	"flag"
	"log"
	"net/http"
	"os"
	"time"

	"kilo2api/internal/config"
	"kilo2api/internal/deploy"
	"kilo2api/internal/gateway"
	"kilo2api/internal/httpapi"
	"kilo2api/internal/kilo"
	"kilo2api/internal/rpc"
)

func main() {
	stdio := flag.Bool("stdio", false, "以 stdio JSON-RPC 模式启动（Vercel 上由 Node 薄层拉起）")
	listen := flag.String("listen", "", "监听地址，默认取 PORT（:8080）")
	deployMode := flag.Bool("deploy", false, "一键部署 Vercel：1 个网关 + N 个节点")
	vercelToken := flag.String("vercel-token", os.Getenv("VERCEL_TOKEN"), "Vercel Access Token（不传则交互式引导获取）")
	teamID := flag.String("team", "", "Vercel Team ID（可选）")
	nodeCount := flag.Int("nodes", 5, "部署的节点数量")
	apiKey := flag.String("api-key", os.Getenv("API_KEY"), "网关与节点共用的 API Key（不传则自动生成）")
	sourceDir := flag.String("source-dir", ".", "仓库源码目录（供 Vercel 构建）")
	baseURL := flag.String("base-url", "", "上游网关地址（默认官方）")
	prune := flag.Bool("prune", false, "缩容时删除多余的节点项目")
	flag.Parse()

	if *deployMode {
		token := *vercelToken
		if token == "" {
			token = deploy.PromptToken(os.Stdout, os.Stdin)
		}
		if token == "" {
			log.Fatal("未提供 Vercel token")
		}
		options := deploy.Options{
			Token:     token,
			TeamID:    *teamID,
			NodeCount: *nodeCount,
			APIKey:    *apiKey,
			BaseURL:   *baseURL,
			SourceDir: *sourceDir,
			Prune:     *prune,
			Out:       os.Stdout,
		}
		if err := deploy.Run(context.Background(), options); err != nil {
			log.Fatalf("部署失败: %v", err)
		}
		return
	}

	cfg, err := config.Load()
	if err != nil {
		log.Fatalf("配置错误: %v", err)
	}
	service, err := kilo.NewService(cfg)
	if err != nil {
		log.Fatalf("初始化失败: %v", err)
	}

	var pool *gateway.Pool
	if cfg.Mode == "gateway" && len(cfg.Nodes) > 0 {
		pool = gateway.New(cfg.Nodes, cfg.NodeKey, cfg.NodeStrategy, cfg.NodeMaxAttempts)
		log.Printf("gateway 模式：%d 个节点，策略=%s，最多尝试=%d", pool.Size(), cfg.NodeStrategy, cfg.NodeMaxAttempts)
	}

	if *stdio {
		log.Printf("kilo2api (stdio rpc) v%s mode=%s upstream=%s timeout=%s", config.Version, cfg.Mode, cfg.BaseURL, cfg.Timeout)
		if err := rpc.New(cfg, service, pool).ServeStdio(); err != nil {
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
		Handler:           httpapi.New(cfg, service, pool),
		ReadHeaderTimeout: 15 * time.Second,
	}
	log.Printf("kilo2api (http) v%s mode=%s listening on %s upstream=%s timeout=%s proxy=%t", config.Version, cfg.Mode, addr, cfg.BaseURL, cfg.Timeout, cfg.ProxyURL != "")
	if err := server.ListenAndServe(); err != nil && err != http.ErrServerClosed {
		log.Fatal(err)
	}
}
