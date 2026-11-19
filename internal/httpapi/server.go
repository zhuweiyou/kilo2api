// Package httpapi 是本地 / Docker 的 HTTP 入口（go-chi）。
package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"

	"github.com/go-chi/chi/v5"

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

// Server 持有路由所需依赖。
type Server struct {
	cfg     config.Config
	service *kilo.Service
	pool    *gateway.Pool
}

func writeJSON(w http.ResponseWriter, status int, payload any, headers map[string]string) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	for key, value := range headers {
		w.Header().Set(key, value)
	}
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}

// New 用 go-chi 声明式路由：公开路由 + 鉴权分组（中间件），handler 内不再判断鉴权。
func New(cfg config.Config, service *kilo.Service, pool *gateway.Pool) http.Handler {
	server := &Server{cfg: cfg, service: service, pool: pool}
	router := chi.NewRouter()
	router.Use(server.cors)

	router.Get("/", server.health)
	router.Get("/health", server.health)
	router.Get("/ip", server.ip)

	router.Group(func(api chi.Router) {
		api.Use(server.auth)
		api.Get("/v1/models", server.models)
		api.Get("/models", server.models)
		api.Post("/v1/chat/completions", server.chat)
		api.Post("/chat/completions", server.chat)
		api.Post("/v1/messages", server.messages)
		api.Post("/v1/responses", server.responses)
	})

	router.NotFound(func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusNotFound, kilo.LocalError("Not found", "not_found"), nil)
	})
	return router
}

// auth 是鉴权中间件：统一在路由组上生效。
func (s *Server) auth(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		token := r.Header.Get("Authorization")
		if token == "" {
			token = r.Header.Get("X-API-Key")
		}
		if !s.cfg.Authorized(token) {
			writeJSON(w, http.StatusUnauthorized, kilo.LocalError("Invalid API key", "invalid_api_key"), nil)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// cors 是跨域中间件。
func (s *Server) cors(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Access-Control-Allow-Origin", "*")
		w.Header().Set("Access-Control-Allow-Methods", "GET, POST, OPTIONS")
		w.Header().Set("Access-Control-Allow-Headers", "Authorization, X-API-Key, x-api-key, Content-Type")
		if r.Method == http.MethodOptions {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func (s *Server) health(w http.ResponseWriter, r *http.Request) {
	payload := map[string]any{
		"status":    "ok",
		"version":   config.Version,
		"endpoints": endpointList,
		"proxy":     s.cfg.ProxyURL != "",
		"mode":      s.cfg.Mode,
	}
	if s.pool != nil && s.pool.Size() > 0 {
		payload["nodes"] = s.pool.Size()
	}
	writeJSON(w, http.StatusOK, payload, nil)
}

func (s *Server) ip(w http.ResponseWriter, r *http.Request) {
	found, source, ok := kilo.LookupIP()
	if !ok {
		writeJSON(w, http.StatusBadGateway, kilo.TransportError("all IP providers failed"), nil)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ip": found, "source": source}, nil)
}

func (s *Server) models(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), s.cfg.Timeout)
	defer cancel()
	if s.pool != nil && s.pool.Size() > 0 {
		response, err := s.pool.Do(ctx, http.MethodGet, r.URL.Path, r.Header, nil)
		if err != nil {
			writeJSON(w, http.StatusBadGateway, kilo.TransportError(err.Error()), nil)
			return
		}
		proxyResponse(w, response)
		return
	}
	list, err := s.service.FreeModels(ctx)
	if err != nil {
		writeJSON(w, http.StatusBadGateway, kilo.TransportError(err.Error()), nil)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"object": "list", "data": list}, nil)
}

func (s *Server) chat(w http.ResponseWriter, r *http.Request) {
	raw, payload, ok := readJSONBody(w, r)
	if !ok {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), s.cfg.Timeout)
	defer cancel()

	if s.pool != nil && s.pool.Size() > 0 {
		response, err := s.pool.Do(ctx, r.Method, r.URL.Path, r.Header, raw)
		if err != nil {
			writeJSON(w, http.StatusBadGateway, kilo.TransportError(err.Error()), nil)
			return
		}
		proxyResponse(w, response)
		return
	}

	model, errBody, status := s.service.ResolveModel(ctx, payload)
	if errBody != nil {
		writeJSON(w, status, errBody, nil)
		return
	}

	if stream, _ := payload["stream"].(bool); !stream {
		result, err := s.service.Complete(ctx, payload, model)
		if err != nil {
			writeUpstreamError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, result, nil)
		return
	}

	response, err := s.service.ChatStream(ctx, payload, model)
	if err != nil {
		writeUpstreamError(w, err)
		return
	}
	defer func() { _ = response.Body.Close() }()

	writeSSEHeaders(w)
	writeMirroredStream(w, response.Body)
}

func (s *Server) messages(w http.ResponseWriter, r *http.Request) {
	raw, payload, ok := readJSONBody(w, r)
	if !ok {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), s.cfg.Timeout)
	defer cancel()

	if s.pool != nil && s.pool.Size() > 0 {
		response, err := s.pool.Do(ctx, r.Method, r.URL.Path, r.Header, raw)
		if err != nil {
			writeJSON(w, http.StatusBadGateway, kilo.TransportError(err.Error()), nil)
			return
		}
		proxyResponse(w, response)
		return
	}

	chatPayload := kilo.AnthropicToChat(payload)
	model, errBody, status := s.service.ResolveModel(ctx, chatPayload)
	if errBody != nil {
		writeJSON(w, status, errBody, nil)
		return
	}
	result, err := s.service.Complete(ctx, chatPayload, model)
	if err != nil {
		writeUpstreamError(w, err)
		return
	}
	if stream, _ := payload["stream"].(bool); stream {
		writeSSEHeaders(w)
		_, _ = w.Write([]byte(kilo.AnthropicSSE(result, model)))
		return
	}
	writeJSON(w, http.StatusOK, kilo.ChatToAnthropic(result, model), nil)
}

func (s *Server) responses(w http.ResponseWriter, r *http.Request) {
	raw, payload, ok := readJSONBody(w, r)
	if !ok {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), s.cfg.Timeout)
	defer cancel()

	if s.pool != nil && s.pool.Size() > 0 {
		response, err := s.pool.Do(ctx, r.Method, r.URL.Path, r.Header, raw)
		if err != nil {
			writeJSON(w, http.StatusBadGateway, kilo.TransportError(err.Error()), nil)
			return
		}
		proxyResponse(w, response)
		return
	}

	chatPayload := kilo.ResponsesToChat(payload)
	model, errBody, status := s.service.ResolveModel(ctx, chatPayload)
	if errBody != nil {
		writeJSON(w, status, errBody, nil)
		return
	}
	result, err := s.service.Complete(ctx, chatPayload, model)
	if err != nil {
		writeUpstreamError(w, err)
		return
	}
	if stream, _ := payload["stream"].(bool); stream {
		writeSSEHeaders(w)
		_, _ = w.Write([]byte(kilo.ResponsesSSE(result, model)))
		return
	}
	writeJSON(w, http.StatusOK, kilo.ChatToResponses(result, model), nil)
}

func readJSONBody(w http.ResponseWriter, r *http.Request) ([]byte, map[string]any, bool) {
	if r.ContentLength > maxBodyBytes {
		writeJSON(w, http.StatusRequestEntityTooLarge, kilo.LocalError("request body too large", "payload_too_large"), nil)
		return nil, nil, false
	}
	raw, err := io.ReadAll(io.LimitReader(r.Body, maxBodyBytes+1))
	if err != nil || len(raw) > maxBodyBytes {
		writeJSON(w, http.StatusBadRequest, kilo.LocalError("Invalid JSON body", "invalid_json"), nil)
		return nil, nil, false
	}
	var payload map[string]any
	if err := json.Unmarshal(raw, &payload); err != nil {
		writeJSON(w, http.StatusBadRequest, kilo.LocalError("Invalid JSON body", "invalid_json"), nil)
		return nil, nil, false
	}
	return raw, payload, true
}

func writeSSEHeaders(w http.ResponseWriter) {
	w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache, no-transform")
	w.Header().Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)
	if flusher, ok := w.(http.Flusher); ok {
		flusher.Flush()
	}
}

func writeMirroredStream(w http.ResponseWriter, body io.Reader) {
	flusher, _ := w.(http.Flusher)
	mirror := kilo.NewMirror()
	buffer := make([]byte, 4096)
	for {
		read, err := body.Read(buffer)
		if read > 0 {
			if out := mirror.Push(buffer[:read]); len(out) > 0 {
				if _, writeErr := w.Write(out); writeErr != nil {
					return
				}
				if flusher != nil {
					flusher.Flush()
				}
			}
		}
		if err != nil {
			break
		}
	}
	if tail := mirror.Finish(); len(tail) > 0 {
		_, _ = w.Write(tail)
		if flusher != nil {
			flusher.Flush()
		}
	}
}

func proxyResponse(w http.ResponseWriter, response *http.Response) {
	defer func() { _ = response.Body.Close() }()
	for key, values := range response.Header {
		if strings.EqualFold(key, "Content-Length") {
			continue
		}
		for _, value := range values {
			w.Header().Add(key, value)
		}
	}
	w.WriteHeader(response.StatusCode)
	flusher, _ := w.(http.Flusher)
	buffer := make([]byte, 4096)
	for {
		read, err := response.Body.Read(buffer)
		if read > 0 {
			if _, writeErr := w.Write(buffer[:read]); writeErr != nil {
				return
			}
			if flusher != nil {
				flusher.Flush()
			}
		}
		if err != nil {
			break
		}
	}
}

func writeUpstreamError(w http.ResponseWriter, err error) {
	var upstream *kilo.UpstreamError
	if errors.As(err, &upstream) {
		headers := map[string]string{}
		if upstream.RetryAfter != "" {
			headers["Retry-After"] = upstream.RetryAfter
		}
		writeJSON(w, upstream.Status, kilo.ErrorBody(upstream.Status, upstream.Body), headers)
		return
	}
	writeJSON(w, http.StatusBadGateway, kilo.TransportError(err.Error()), nil)
}
