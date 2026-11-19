package kilo

import (
	"io"
	"net/http"
	"strings"
	"time"
)

const ipProviderTimeout = 8 * time.Second

// LookupIP 只查询 Cloudflare trace（https://1.1.1.1/cdn-cgi/trace），
// 各端行为一致；trace 还会带上 warp/loc 等信息，这里只取 ip。
func LookupIP() (string, string, bool) {
	const source = "https://1.1.1.1/cdn-cgi/trace"
	text := getText(source)
	if text == "" {
		return "", "", false
	}
	for _, line := range strings.Split(text, "\n") {
		key, value, ok := strings.Cut(strings.TrimSpace(line), "=")
		if !ok {
			continue
		}
		if key == "ip" && value != "" {
			return value, source, true
		}
	}
	return "", "", false
}

func getText(source string) string {
	client := &http.Client{Timeout: ipProviderTimeout}
	response, err := client.Get(source)
	if err != nil {
		return ""
	}
	defer func() { _ = response.Body.Close() }()
	if response.StatusCode != http.StatusOK {
		return ""
	}
	body, err := io.ReadAll(io.LimitReader(response.Body, 8192))
	if err != nil {
		return ""
	}
	return string(body)
}
