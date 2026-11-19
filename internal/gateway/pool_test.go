package gateway

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
)

func doGet(t *testing.T, pool *Pool) *http.Response {
	t.Helper()
	response, err := pool.Do(context.Background(), http.MethodGet, "/test", http.Header{}, nil)
	if err != nil {
		t.Fatalf("Do: %v", err)
	}
	return response
}

func TestFailoverAndCooldown(t *testing.T) {
	var badCalls, goodCalls int64
	bad := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt64(&badCalls, 1)
		http.Error(w, "boom", http.StatusInternalServerError)
	}))
	defer bad.Close()
	good := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt64(&goodCalls, 1)
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("ok"))
	}))
	defer good.Close()

	pool := New([]string{bad.URL, good.URL}, "", "round_robin", 2)

	response := doGet(t, pool)
	if response.StatusCode != http.StatusOK {
		t.Fatalf("status = %d，期望自动切到健康节点", response.StatusCode)
	}
	_ = response.Body.Close()

	total, available, cooling := pool.Stats()
	if total != 2 || available != 1 || cooling != 1 {
		t.Fatalf("stats = %d/%d/%d，期望 2 总 / 1 可用 / 1 冷却", total, available, cooling)
	}

	// 坏节点进入冷却后，下一请求应只打健康节点。
	beforeBad := atomic.LoadInt64(&badCalls)
	beforeGood := atomic.LoadInt64(&goodCalls)
	second := doGet(t, pool)
	_ = second.Body.Close()
	if atomic.LoadInt64(&badCalls) != beforeBad {
		t.Fatalf("冷却中的坏节点仍被请求")
	}
	if atomic.LoadInt64(&goodCalls) != beforeGood+1 {
		t.Fatalf("健康节点未被使用")
	}
}

func TestRoundRobinAlternates(t *testing.T) {
	var first, second int64
	one := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt64(&first, 1)
		w.WriteHeader(http.StatusOK)
	}))
	defer one.Close()
	two := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt64(&second, 1)
		w.WriteHeader(http.StatusOK)
	}))
	defer two.Close()

	pool := New([]string{one.URL, two.URL}, "", "round_robin", 1)
	for index := 0; index < 4; index++ {
		response := doGet(t, pool)
		_ = response.Body.Close()
	}
	if atomic.LoadInt64(&first) != 2 || atomic.LoadInt64(&second) != 2 {
		t.Fatalf("轮询分布 = %d/%d，期望 2/2", first, second)
	}
}
