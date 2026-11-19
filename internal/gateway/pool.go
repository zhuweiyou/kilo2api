// Package gateway 实现网关模式：把请求轮询转发到配置的节点。
package gateway

import (
	"bytes"
	"context"
	"fmt"
	"net/http"
	"sync/atomic"
)

// Pool 是节点的轮询池。
type Pool struct {
	nodes   []string
	key     string
	client  *http.Client
	counter uint64
}

func New(nodes []string, key string) *Pool {
	return &Pool{nodes: nodes, key: key, client: &http.Client{}}
}

func (p *Pool) Size() int {
	if p == nil {
		return 0
	}
	return len(p.nodes)
}

func (p *Pool) pick() (string, error) {
	if p == nil || len(p.nodes) == 0 {
		return "", fmt.Errorf("no gateway nodes configured")
	}
	next := atomic.AddUint64(&p.counter, 1)
	return p.nodes[int(next-1)%len(p.nodes)], nil
}

// Do 把请求转发到一个节点，返回节点响应（正文由调用方接管）。
func (p *Pool) Do(ctx context.Context, method, path string, header http.Header, body []byte) (*http.Response, error) {
	node, err := p.pick()
	if err != nil {
		return nil, err
	}
	request, err := http.NewRequestWithContext(ctx, method, node+path, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	for key, values := range header {
		if isHopByHop(key) {
			continue
		}
		for _, value := range values {
			request.Header.Add(key, value)
		}
	}
	if p.key != "" {
		request.Header.Set("Authorization", "Bearer "+p.key)
	}
	return p.client.Do(request)
}

func isHopByHop(key string) bool {
	switch http.CanonicalHeaderKey(key) {
	case "Connection", "Keep-Alive", "Proxy-Authenticate", "Proxy-Authorization",
		"Te", "Trailers", "Transfer-Encoding", "Upgrade", "Host":
		return true
	default:
		return false
	}
}
