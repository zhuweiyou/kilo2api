// Package rpc 提供 JSON-RPC 2.0（stdio），供 Vercel 的 Node 薄层调用。
package rpc

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net/http"
	"os"
	"strings"
	"sync"

	"kilo2api/internal/config"
	"kilo2api/internal/gateway"
	"kilo2api/internal/kilo"
)

const maxBodyBytes = 32 << 20

var endpointList = []string{
	"/v1/chat/completions", "/chat/completions",
	"/v1/messages", "/v1/responses",
	"/v1/models", "/models", "/health", "/ip",
}

type request struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      any             `json:"id"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params"`
}

type emitter func(msg map[string]any)

// Handler 持有 RPC 需要的依赖。
type Handler struct {
	cfg     config.Config
	service *kilo.Service
	pool    *gateway.Pool
}

func New(cfg config.Config, service *kilo.Service, pool *gateway.Pool) *Handler {
	return &Handler{cfg: cfg, service: service, pool: pool}
}

func emitResult(emit emitter, id any, result any) {
	emit(map[string]any{"jsonrpc": "2.0", "id": id, "result": result})
}

func emitError(emit emitter, id any, code int, message string) {
	emit(map[string]any{"jsonrpc": "2.0", "id": id, "error": map[string]any{"code": code, "message": message}})
}

func emitNotify(emit emitter, id any, method string, params any) {
	emit(map[string]any{"jsonrpc": "2.0", "id": id, "method": method, "params": params})
}

// Handle 处理一条 JSON-RPC 请求。
func (h *Handler) Handle(ctx context.Context, raw []byte, emit emitter) {
	var req request
	if err := json.Unmarshal(raw, &req); err != nil {
		emitError(emit, nil, -32700, "parse error")
		return
	}
	ctx, cancel := context.WithTimeout(ctx, h.cfg.Timeout)
	defer cancel()

	switch req.Method {
	case "health":
		payload := map[string]any{"status": "ok", "version": config.Version, "endpoints": endpointList, "proxy": h.cfg.ProxyURL != "", "mode": h.cfg.Mode}
		if h.pool != nil && h.pool.Size() > 0 {
			payload["nodes"] = h.pool.Size()
		}
		emitResult(emit, req.ID, payload)
	case "models":
		if h.pool != nil && h.pool.Size() > 0 {
			response, err := h.pool.Do(ctx, http.MethodGet, "/v1/models", http.Header{"Content-Type": {"application/json"}}, nil)
			if err != nil {
				emitError(emit, req.ID, -32000, err.Error())
				return
			}
			defer func() { _ = response.Body.Close() }()
			body, _ := io.ReadAll(io.LimitReader(response.Body, maxBodyBytes))
			var result map[string]any
			if err := json.Unmarshal(body, &result); err != nil {
				emitError(emit, req.ID, -32000, "invalid models response")
				return
			}
			emitResult(emit, req.ID, result)
			return
		}
		list, err := h.service.FreeModels(ctx)
		if err != nil {
			emitError(emit, req.ID, -32000, err.Error())
			return
		}
		emitResult(emit, req.ID, map[string]any{"object": "list", "data": list})
	case "ip":
		found, source, ok := kilo.LookupIP()
		if !ok {
			emitError(emit, req.ID, -32000, "all IP providers failed")
			return
		}
		emitResult(emit, req.ID, map[string]any{"ip": found, "source": source})
	case "chat":
		h.handleChat(ctx, req, emit)
	case "messages":
		h.handleCompat(ctx, req, emit, "messages")
	case "responses":
		h.handleCompat(ctx, req, emit, "responses")
	default:
		emitError(emit, req.ID, -32601, "method not found")
	}
}

type chatParams struct {
	Body   json.RawMessage `json:"body"`
	Stream bool            `json:"stream"`
}

func (h *Handler) handleChat(ctx context.Context, req request, emit emitter) {
	var params chatParams
	if err := json.Unmarshal(req.Params, &params); err != nil {
		emitError(emit, req.ID, -32602, "invalid params")
		return
	}
	var payload map[string]any
	if err := json.Unmarshal(params.Body, &payload); err != nil {
		emitError(emit, req.ID, -32602, "invalid body")
		return
	}

	// 网关模式：把请求转发到节点。
	if h.pool != nil && h.pool.Size() > 0 {
		h.handleGatewayChat(ctx, req, params, emit)
		return
	}

	model, errBody, status := h.service.ResolveModel(ctx, payload)
	if errBody != nil {
		emitResult(emit, req.ID, map[string]any{"status": status, "error": errBody})
		return
	}

	if !params.Stream {
		result, err := h.service.Complete(ctx, payload, model)
		if err != nil {
			h.emitUpstream(emit, req.ID, err)
			return
		}
		emitResult(emit, req.ID, result)
		return
	}

	response, err := h.service.ChatStream(ctx, payload, model)
	if err != nil {
		h.emitUpstream(emit, req.ID, err)
		return
	}
	defer func() { _ = response.Body.Close() }()

	mirror := kilo.NewMirror()
	buffer := make([]byte, 4096)
	for {
		read, readErr := response.Body.Read(buffer)
		if read > 0 {
			if out := mirror.Push(buffer[:read]); len(out) > 0 {
				emitNotify(emit, req.ID, "sse", map[string]any{"data": string(out)})
			}
		}
		if readErr != nil {
			break
		}
	}
	if tail := mirror.Finish(); len(tail) > 0 {
		emitNotify(emit, req.ID, "sse", map[string]any{"data": string(tail)})
	}
	if h.cfg.Debug {
		log.Printf("[rpc] stream done model=%s", model)
	}
	emitNotify(emit, req.ID, "end", map[string]any{})
}

func (h *Handler) handleCompat(ctx context.Context, req request, emit emitter, kind string) {
	var params chatParams
	if err := json.Unmarshal(req.Params, &params); err != nil {
		emitError(emit, req.ID, -32602, "invalid params")
		return
	}
	var payload map[string]any
	if err := json.Unmarshal(params.Body, &payload); err != nil {
		emitError(emit, req.ID, -32602, "invalid body")
		return
	}
	path := "/v1/" + kind

	if h.pool != nil && h.pool.Size() > 0 {
		response, err := h.pool.Do(ctx, http.MethodPost, path, http.Header{"Content-Type": {"application/json"}}, params.Body)
		if err != nil {
			emitError(emit, req.ID, -32000, err.Error())
			return
		}
		defer func() { _ = response.Body.Close() }()
		if response.StatusCode != http.StatusOK {
			text, _ := io.ReadAll(io.LimitReader(response.Body, 64<<10))
			emitResult(emit, req.ID, map[string]any{"status": response.StatusCode, "error": kilo.ErrorBody(response.StatusCode, text)})
			return
		}
		if params.Stream {
			buffer := make([]byte, 4096)
			for {
				read, readErr := response.Body.Read(buffer)
				if read > 0 {
					emitNotify(emit, req.ID, "sse", map[string]any{"data": string(buffer[:read])})
				}
				if readErr != nil {
					break
				}
			}
			emitNotify(emit, req.ID, "end", map[string]any{})
			return
		}
		body, _ := io.ReadAll(io.LimitReader(response.Body, maxBodyBytes))
		var result map[string]any
		if err := json.Unmarshal(body, &result); err != nil {
			emitError(emit, req.ID, -32000, "invalid gateway response")
			return
		}
		emitResult(emit, req.ID, result)
		return
	}

	chatPayload := payload
	if kind == "messages" {
		chatPayload = kilo.AnthropicToChat(payload)
	} else {
		chatPayload = kilo.ResponsesToChat(payload)
	}
	model, errBody, status := h.service.ResolveModel(ctx, chatPayload)
	if errBody != nil {
		emitResult(emit, req.ID, map[string]any{"status": status, "error": errBody})
		return
	}
	result, err := h.service.Complete(ctx, chatPayload, model)
	if err != nil {
		h.emitUpstream(emit, req.ID, err)
		return
	}
	if params.Stream {
		var sse string
		if kind == "messages" {
			sse = kilo.AnthropicSSE(result, model)
		} else {
			sse = kilo.ResponsesSSE(result, model)
		}
		emitNotify(emit, req.ID, "sse", map[string]any{"data": sse})
		emitNotify(emit, req.ID, "end", map[string]any{})
		return
	}
	if kind == "messages" {
		emitResult(emit, req.ID, kilo.ChatToAnthropic(result, model))
	} else {
		emitResult(emit, req.ID, kilo.ChatToResponses(result, model))
	}
}

func (h *Handler) handleGatewayChat(ctx context.Context, req request, params chatParams, emit emitter) {
	response, err := h.pool.Do(ctx, http.MethodPost, "/v1/chat/completions", http.Header{"Content-Type": {"application/json"}}, params.Body)
	if err != nil {
		emitError(emit, req.ID, -32000, err.Error())
		return
	}
	defer func() { _ = response.Body.Close() }()

	if response.StatusCode != http.StatusOK {
		text, _ := io.ReadAll(io.LimitReader(response.Body, 64<<10))
		emitResult(emit, req.ID, map[string]any{
			"status":     response.StatusCode,
			"retryAfter": response.Header.Get("Retry-After"),
			"error":      kilo.ErrorBody(response.StatusCode, text),
		})
		return
	}

	if !params.Stream {
		body, _ := io.ReadAll(io.LimitReader(response.Body, maxBodyBytes))
		var result map[string]any
		if err := json.Unmarshal(body, &result); err != nil {
			emitError(emit, req.ID, -32000, "invalid gateway response")
			return
		}
		emitResult(emit, req.ID, result)
		return
	}

	buffer := make([]byte, 4096)
	for {
		read, readErr := response.Body.Read(buffer)
		if read > 0 {
			emitNotify(emit, req.ID, "sse", map[string]any{"data": string(buffer[:read])})
		}
		if readErr != nil {
			break
		}
	}
	emitNotify(emit, req.ID, "end", map[string]any{})
}

func (h *Handler) emitUpstream(emit emitter, id any, err error) {
	var upstream *kilo.UpstreamError
	if errors.As(err, &upstream) {
		emitResult(emit, id, map[string]any{
			"status":     upstream.Status,
			"retryAfter": upstream.RetryAfter,
			"error":      kilo.ErrorBody(upstream.Status, upstream.Body),
		})
		return
	}
	emitError(emit, id, -32000, err.Error())
}

// ServeStdio 从 stdin 读 NDJSON 请求，逐条处理；输出用互斥锁串行化。
func (h *Handler) ServeStdio() error {
	encoder := json.NewEncoder(os.Stdout)
	var mu sync.Mutex
	emit := func(msg map[string]any) {
		mu.Lock()
		defer mu.Unlock()
		_ = encoder.Encode(msg)
	}

	var wg sync.WaitGroup
	scanner := bufio.NewScanner(os.Stdin)
	scanner.Buffer(make([]byte, 0, 64*1024), maxBodyBytes)
	for scanner.Scan() {
		line := scanner.Bytes()
		if len(strings.TrimSpace(string(line))) == 0 {
			continue
		}
		raw := append([]byte(nil), line...)
		wg.Add(1)
		go func() {
			defer wg.Done()
			h.Handle(context.Background(), raw, emit)
		}()
	}
	wg.Wait()
	return scanner.Err()
}
