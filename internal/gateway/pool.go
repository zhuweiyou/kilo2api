// Package gateway 实现网关模式：按策略选择节点、失败冷却与自动切换。
// 所有状态只在内存里（Vercel 非常驻，冷启动即重置），不做持久化。
package gateway

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"math/rand/v2"
	"net/http"
	"sync"
	"time"
)

const (
	strategyRoundRobin = "round_robin"
	strategyRandom     = "random"
	strategyFill       = "fill"

	baseCooldown = 5 * time.Second
	maxCooldown  = 60 * time.Second
)

type nodeState struct {
	url           string
	failures      int
	cooldownUntil time.Time
}

func (n *nodeState) cooling(now time.Time) bool {
	return now.Before(n.cooldownUntil)
}

// Pool 是节点池，带内存级失败冷却。
type Pool struct {
	mu          sync.Mutex
	nodes       []*nodeState
	key         string
	strategy    string
	maxAttempts int
	roundRobin  uint64
	client      *http.Client
}

func New(nodes []string, key, strategy string, maxAttempts int) *Pool {
	if strategy != strategyRandom && strategy != strategyFill {
		strategy = strategyRoundRobin
	}
	if maxAttempts < 1 {
		maxAttempts = 3
	}
	states := make([]*nodeState, 0, len(nodes))
	for _, url := range nodes {
		states = append(states, &nodeState{url: url})
	}
	return &Pool{nodes: states, key: key, strategy: strategy, maxAttempts: maxAttempts, client: &http.Client{}}
}

func (p *Pool) Size() int {
	if p == nil {
		return 0
	}
	return len(p.nodes)
}

// Stats 返回总数 / 可用 / 冷却中（供 /health 展示）。
func (p *Pool) Stats() (total, available, cooling int) {
	if p == nil {
		return 0, 0, 0
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	now := time.Now()
	for _, node := range p.nodes {
		if node.cooling(now) {
			cooling++
		} else {
			available++
		}
	}
	return len(p.nodes), available, cooling
}

// Do 按策略挑节点转发；遇到传输错误或 429/5xx 会把该节点打入冷却并换下一个节点重试。
func (p *Pool) Do(ctx context.Context, method, path string, header http.Header, body []byte) (*http.Response, error) {
	attempts := p.maxAttempts
	if attempts > len(p.nodes) {
		attempts = len(p.nodes)
	}
	tried := make(map[int]bool)
	var lastErr error
	var lastResp *http.Response

	for attempt := 0; attempt < attempts; attempt++ {
		index, err := p.pick(tried)
		if err != nil {
			break
		}
		tried[index] = true
		node := p.nodes[index]

		response, err := p.send(ctx, node.url, method, path, header, body)
		if err != nil {
			p.markFailure(index)
			lastErr = err
			continue
		}
		if response.StatusCode == http.StatusTooManyRequests || response.StatusCode >= 500 {
			p.markFailure(index)
			if attempt+1 >= attempts {
				return response, nil
			}
			drain(response, 64<<10)
			lastResp = response
			continue
		}
		p.markSuccess(index)
		return response, nil
	}
	if lastResp != nil {
		return lastResp, nil
	}
	if lastErr != nil {
		return nil, lastErr
	}
	return nil, fmt.Errorf("no available gateway node")
}

func (p *Pool) send(ctx context.Context, nodeURL, method, path string, header http.Header, body []byte) (*http.Response, error) {
	request, err := http.NewRequestWithContext(ctx, method, nodeURL+path, bytes.NewReader(body))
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

// pick 先排除试过的和冷却中的；如果全部都冷却，则按最早恢复的兜底（fail-open）。
func (p *Pool) pick(tried map[int]bool) (int, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	now := time.Now()

	candidates := make([]int, 0, len(p.nodes))
	for index, node := range p.nodes {
		if tried[index] || node.cooling(now) {
			continue
		}
		candidates = append(candidates, index)
	}
	if len(candidates) == 0 {
		for index := range p.nodes {
			if !tried[index] {
				candidates = append(candidates, index)
			}
		}
	}
	if len(candidates) == 0 {
		return -1, fmt.Errorf("no available gateway node")
	}

	switch p.strategy {
	case strategyRandom:
		return candidates[rand.IntN(len(candidates))], nil
	case strategyFill:
		return candidates[0], nil
	default:
		p.roundRobin++
		return candidates[int((p.roundRobin-1)%uint64(len(candidates)))], nil
	}
}

func (p *Pool) markFailure(index int) {
	p.mu.Lock()
	defer p.mu.Unlock()
	node := p.nodes[index]
	node.failures++
	shift := node.failures - 1
	if shift > 4 {
		shift = 4
	}
	cooldown := baseCooldown * time.Duration(1<<shift)
	if cooldown > maxCooldown {
		cooldown = maxCooldown
	}
	node.cooldownUntil = time.Now().Add(cooldown)
}

func (p *Pool) markSuccess(index int) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.nodes[index].failures = 0
	p.nodes[index].cooldownUntil = time.Time{}
}

func drain(response *http.Response, limit int64) {
	if response == nil || response.Body == nil {
		return
	}
	_, _ = io.Copy(io.Discard, io.LimitReader(response.Body, limit))
	_ = response.Body.Close()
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
