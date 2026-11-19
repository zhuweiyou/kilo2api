// Package config 收拢可由环境变量控制的配置：启动时读一次、校验一次。
package config

import (
	"fmt"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"
)

// Version 由构建期注入（-ldflags "-X kilo2api/internal/config.Version=x.y.z"），默认 dev。
var Version = "dev"

const (
	DefaultBaseURL        = "https://ai-gateway.kilo.ai/api/v1"
	DefaultModel          = "kilo-auto/free"
	AnonymousToken        = "anonymous"
	DefaultUserAgent      = "opencode-kilo-provider/7.0.0"
	DefaultEditorName     = "Kilo CLI 7.0.0"
	DefaultPort           = "8080"
	DefaultConnectTimeout = 90 * time.Second
	// DefaultTimeout 是单次请求的总超时上限，对齐 Vercel 免费计划 5 分钟。
	DefaultTimeout = 5 * time.Minute
)

// Config 是启动时的配置快照。
type Config struct {
	APIKeys        []string
	Debug          bool
	Port           string
	BaseURL        string
	ConnectTimeout time.Duration
	Timeout        time.Duration
	ProxyURL       string
	// Mode: standalone（默认，直连上游）/ gateway（聚合节点）/ node（作为节点直连上游）。
	Mode            string
	Nodes           []string
	NodeKey         string
	NodeStrategy    string
	NodeMaxAttempts int
}

// Load 读取环境变量；非法值直接报错，避免“以为配了其实没生效”。
func Load() (Config, error) {
	base := strings.TrimRight(strings.TrimSpace(os.Getenv("KILO2API_BASE_URL")), "/")
	if base == "" {
		base = DefaultBaseURL
	} else {
		parsed, err := url.Parse(base)
		if err != nil || parsed.Host == "" || (parsed.Scheme != "http" && parsed.Scheme != "https") {
			return Config{}, fmt.Errorf("KILO2API_BASE_URL 必须是 http(s) 地址，当前为 %q", base)
		}
	}

	proxy := strings.TrimSpace(os.Getenv("PROXY_URL"))
	if proxy != "" {
		parsed, err := url.Parse(proxy)
		if err != nil || parsed.Host == "" {
			return Config{}, fmt.Errorf("PROXY_URL 非法: %q", proxy)
		}
		switch strings.ToLower(parsed.Scheme) {
		case "http", "https", "socks5", "socks5h":
		default:
			return Config{}, fmt.Errorf("PROXY_URL 只支持 http/https/socks5，当前协议为 %q", parsed.Scheme)
		}
	}

	mode, err := loadMode()
	if err != nil {
		return Config{}, err
	}
	nodes, err := loadNodes()
	if err != nil {
		return Config{}, err
	}
	strategy, err := loadNodeStrategy()
	if err != nil {
		return Config{}, err
	}

	return Config{
		APIKeys:         splitKeys(os.Getenv("API_KEY")),
		Debug:           os.Getenv("DEBUG") == "true",
		Port:            loadPort(),
		BaseURL:         base,
		ConnectTimeout:  loadConnectTimeout(),
		Timeout:         loadTimeout(),
		ProxyURL:        proxy,
		Mode:            mode,
		Nodes:           nodes,
		NodeKey:         strings.TrimSpace(os.Getenv("NODE_API_KEY")),
		NodeStrategy:    strategy,
		NodeMaxAttempts: loadNodeMaxAttempts(),
	}, nil
}

func loadMode() (string, error) {
	switch strings.ToLower(strings.TrimSpace(os.Getenv("MODE"))) {
	case "", "standalone", "single", "local":
		return "standalone", nil
	case "gateway":
		return "gateway", nil
	case "node":
		return "node", nil
	default:
		return "", fmt.Errorf("MODE 只能是 standalone / gateway / node，当前为 %q", os.Getenv("MODE"))
	}
}

func loadNodes() ([]string, error) {
	raw := strings.TrimSpace(os.Getenv("NODES"))
	if raw == "" {
		return nil, nil
	}
	nodes := make([]string, 0)
	for _, part := range strings.Split(raw, ",") {
		value := strings.TrimRight(strings.TrimSpace(part), "/")
		if value == "" {
			continue
		}
		parsed, err := url.Parse(value)
		if err != nil || parsed.Host == "" || (parsed.Scheme != "http" && parsed.Scheme != "https") {
			return nil, fmt.Errorf("NODES 里的节点地址非法: %q", value)
		}
		nodes = append(nodes, value)
	}
	return nodes, nil
}

func loadNodeStrategy() (string, error) {
	switch strings.ToLower(strings.TrimSpace(os.Getenv("NODE_STRATEGY"))) {
	case "", "round_robin", "round-robin", "rr", "polling":
		return "round_robin", nil
	case "random":
		return "random", nil
	case "fill", "sticky", "first":
		return "fill", nil
	default:
		return "", fmt.Errorf("NODE_STRATEGY 只能是 round_robin / random / fill，当前为 %q", os.Getenv("NODE_STRATEGY"))
	}
}

func loadNodeMaxAttempts() int {
	raw := strings.TrimSpace(os.Getenv("NODE_MAX_ATTEMPTS"))
	if raw == "" {
		return 3
	}
	value, err := strconv.Atoi(raw)
	if err != nil || value < 1 || value > 10 {
		return 3
	}
	return value
}

func splitKeys(raw string) []string {
	keys := make([]string, 0)
	for _, part := range strings.Split(raw, ",") {
		if trimmed := strings.TrimSpace(part); trimmed != "" {
			keys = append(keys, trimmed)
		}
	}
	return keys
}

func loadPort() string {
	raw := strings.TrimSpace(os.Getenv("PORT"))
	if raw == "" {
		return DefaultPort
	}
	port, err := strconv.Atoi(raw)
	if err != nil || port < 1 || port > 65535 {
		return DefaultPort
	}
	return strconv.Itoa(port)
}

func loadConnectTimeout() time.Duration {
	raw := strings.TrimSpace(os.Getenv("KILO2API_CONNECT_TIMEOUT_MS"))
	if raw == "" {
		return DefaultConnectTimeout
	}
	ms, err := strconv.Atoi(raw)
	if err != nil || ms < 1 || ms > 600000 {
		return DefaultConnectTimeout
	}
	return time.Duration(ms) * time.Millisecond
}

// loadTimeout 是单次请求总超时，默认 5 分钟（对齐 Vercel 免费计划上限）。
func loadTimeout() time.Duration {
	raw := strings.TrimSpace(os.Getenv("KILO2API_TIMEOUT_MS"))
	if raw == "" {
		return DefaultTimeout
	}
	ms, err := strconv.Atoi(raw)
	if err != nil || ms < 1000 || ms > 900000 {
		return DefaultTimeout
	}
	return time.Duration(ms) * time.Millisecond
}

// Authorized 校验 Authorization / X-API-Key，空密钥表示不校验。
func (c Config) Authorized(token string) bool {
	if len(c.APIKeys) == 0 {
		return true
	}
	token = strings.TrimSpace(token)
	if strings.HasPrefix(strings.ToLower(token), "bearer ") {
		token = strings.TrimSpace(token[7:])
	}
	for _, key := range c.APIKeys {
		if token == key {
			return true
		}
	}
	return false
}
