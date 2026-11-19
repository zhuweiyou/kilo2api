package kilo

import (
	"bytes"
	"context"
	"crypto/tls"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"time"

	"kilo2api/internal/config"
)

const maxBodyBytes = 32 << 20

// Client 是 Kilo 网关的 HTTP 客户端（复刻官方客户端请求头）。
type Client struct {
	baseURL    string
	token      string
	userAgent  string
	editorName string
	machineID  string
	http       *http.Client
}

// NewClient 构造上游客户端；PROXY_URL 通过 Transport.Proxy 生效。
func NewClient(cfg config.Config) (*Client, error) {
	transport := &http.Transport{
		Proxy: http.ProxyFromEnvironment,
		DialContext: (&net.Dialer{
			Timeout:   cfg.ConnectTimeout,
			KeepAlive: 30 * time.Second,
		}).DialContext,
		TLSHandshakeTimeout:   cfg.ConnectTimeout,
		ResponseHeaderTimeout: cfg.ConnectTimeout,
		MaxIdleConns:          100,
		MaxIdleConnsPerHost:   16,
		IdleConnTimeout:       90 * time.Second,
		ForceAttemptHTTP2:     true,
		TLSClientConfig:       &tls.Config{MinVersion: tls.VersionTLS12},
	}
	if cfg.ProxyURL != "" {
		proxyURL, err := url.Parse(cfg.ProxyURL)
		if err != nil {
			return nil, fmt.Errorf("PROXY_URL 解析失败: %w", err)
		}
		transport.Proxy = http.ProxyURL(proxyURL)
	}
	return &Client{
		baseURL:    cfg.BaseURL,
		token:      config.AnonymousToken,
		userAgent:  config.DefaultUserAgent,
		editorName: config.DefaultEditorName,
		machineID:  randomHex(16),
		http:       &http.Client{Transport: transport},
	}, nil
}

func (c *Client) headers() http.Header {
	header := http.Header{}
	header.Set("Authorization", "Bearer "+c.token)
	header.Set("Content-Type", "application/json")
	header.Set("Accept", "application/json")
	header.Set("User-Agent", c.userAgent)
	header.Set("HTTP-Referer", "https://kilo.ai/")
	header.Set("X-Title", "Kilo Code")
	header.Set("X-KILOCODE-EDITORNAME", c.editorName)
	header.Set("X-KILOCODE-MACHINEID", c.machineID)
	header.Set("X-KILOCODE-TASKID", uuidV4())
	header.Set("X-KILOCODE-PROJECTID", randomHex(20))
	return header
}

// Chat 发出对话请求；429/5xx 重试，返回 200 的上游响应（流式正文由调用方接管）。
func (c *Client) Chat(ctx context.Context, body []byte) (*http.Response, error) {
	var last *UpstreamError
	for attempt := 0; attempt < maxAttempts; attempt++ {
		request, err := http.NewRequestWithContext(ctx, http.MethodPost, c.baseURL+"/chat/completions", bytes.NewReader(body))
		if err != nil {
			return nil, err
		}
		request.Header = c.headers()

		response, err := c.http.Do(request)
		if err != nil {
			if attempt+1 == maxAttempts {
				return nil, err
			}
			sleepWithContext(ctx, backoff(attempt))
			continue
		}
		if response.StatusCode == http.StatusOK {
			return response, nil
		}

		retryAfterValue := response.Header.Get("Retry-After")
		text, _ := io.ReadAll(io.LimitReader(response.Body, 64<<10))
		_ = response.Body.Close()
		last = &UpstreamError{Status: response.StatusCode, Body: text, RetryAfter: retryAfterValue}
		if attempt+1 == maxAttempts || !retryable(response.StatusCode) {
			break
		}
		wait := backoff(attempt)
		if parsed, ok := retryAfter(retryAfterValue); ok {
			wait = parsed
		}
		sleepWithContext(ctx, wait)
	}
	if last != nil {
		return nil, last
	}
	return nil, fmt.Errorf("upstream request failed")
}

// Models 拉取上游模型列表原始 JSON。
func (c *Client) Models(ctx context.Context) ([]byte, error) {
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, c.baseURL+"/models", nil)
	if err != nil {
		return nil, err
	}
	request.Header = c.headers()
	response, err := c.http.Do(request)
	if err != nil {
		return nil, err
	}
	defer func() { _ = response.Body.Close() }()
	if response.StatusCode != http.StatusOK {
		text, _ := io.ReadAll(io.LimitReader(response.Body, 64<<10))
		return nil, &UpstreamError{Status: response.StatusCode, Body: text, RetryAfter: response.Header.Get("Retry-After")}
	}
	return io.ReadAll(io.LimitReader(response.Body, 32<<20))
}

func sleepWithContext(ctx context.Context, duration time.Duration) {
	timer := time.NewTimer(duration)
	defer timer.Stop()
	select {
	case <-ctx.Done():
	case <-timer.C:
	}
}
