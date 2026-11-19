// Package httpapi 是本地 / Docker 的 HTTP 入口（go-chi）。
package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"

	"github.com/go-chi/chi/v5"

	"kilo2api/internal/config"
	"kilo2api/internal/kilo"
)

const maxBodyBytes = 32 << 20

var endpointList = []string{
	"/v1/chat/completions", "/chat/completions", "/v1/models", "/models", "/health", "/ip",
}

func writeJSON(w http.ResponseWriter, status int, payload any, headers map[string]string) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	for key, value := range headers {
		w.Header().Set(key, value)
	}
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}

func withAuth(cfg config.Config, next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		token := r.Header.Get("Authorization")
		if token == "" {
			token = r.Header.Get("X-API-Key")
		}
		if !cfg.Authorized(token) {
			writeJSON(w, http.StatusUnauthorized, kilo.LocalError("Invalid API key", "invalid_api_key"), nil)
			return
		}
		next(w, r)
	}
}

// New 组装 go-chi 路由：/、/health、/ip 公开，其余按 API_KEY 鉴权。
func New(cfg config.Config, service *kilo.Service) http.Handler {
	router := chi.NewRouter()
	router.Use(corsMiddleware)

	router.Get("/", func(w http.ResponseWriter, r *http.Request) { health(w, cfg) })
	router.Get("/health", func(w http.ResponseWriter, r *http.Request) { health(w, cfg) })
	router.Get("/ip", ip)

	models := func(w http.ResponseWriter, r *http.Request) { handleModels(w, r, cfg, service) }
	chat := func(w http.ResponseWriter, r *http.Request) { handleChat(w, r, cfg, service) }
	router.With().Get("/v1/models", withAuth(cfg, models))
	router.With().Get("/models", withAuth(cfg, models))
	router.With().Post("/v1/chat/completions", withAuth(cfg, chat))
	router.With().Post("/chat/completions", withAuth(cfg, chat))

	router.NotFound(func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusNotFound, kilo.LocalError("Not found", "not_found"), nil)
	})
	return router
}

func corsMiddleware(next http.Handler) http.Handler {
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

func health(w http.ResponseWriter, cfg config.Config) {
	writeJSON(w, http.StatusOK, map[string]any{
		"status":    "ok",
		"version":   config.Version,
		"endpoints": endpointList,
		"proxy":     cfg.ProxyURL != "",
	}, nil)
}

func ip(w http.ResponseWriter, r *http.Request) {
	found, source, ok := kilo.LookupIP()
	if !ok {
		writeJSON(w, http.StatusBadGateway, kilo.TransportError("all IP providers failed"), nil)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ip": found, "source": source}, nil)
}

func handleModels(w http.ResponseWriter, r *http.Request, cfg config.Config, service *kilo.Service) {
	ctx, cancel := context.WithTimeout(r.Context(), cfg.Timeout)
	defer cancel()
	list, err := service.FreeModels(ctx)
	if err != nil {
		writeJSON(w, http.StatusBadGateway, kilo.TransportError(err.Error()), nil)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"object": "list", "data": list}, nil)
}

func handleChat(w http.ResponseWriter, r *http.Request, cfg config.Config, service *kilo.Service) {
	if r.ContentLength > maxBodyBytes {
		writeJSON(w, http.StatusRequestEntityTooLarge, kilo.LocalError("request body too large", "payload_too_large"), nil)
		return
	}
	raw, err := io.ReadAll(io.LimitReader(r.Body, maxBodyBytes+1))
	if err != nil {
		writeJSON(w, http.StatusBadRequest, kilo.LocalError("Invalid JSON body", "invalid_json"), nil)
		return
	}
	if len(raw) > maxBodyBytes {
		writeJSON(w, http.StatusRequestEntityTooLarge, kilo.LocalError("request body too large", "payload_too_large"), nil)
		return
	}
	var payload map[string]any
	if err := json.Unmarshal(raw, &payload); err != nil {
		writeJSON(w, http.StatusBadRequest, kilo.LocalError("Invalid JSON body", "invalid_json"), nil)
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), cfg.Timeout)
	defer cancel()

	model, errBody, status := service.ResolveModel(ctx, payload)
	if errBody != nil {
		writeJSON(w, status, errBody, nil)
		return
	}

	stream, _ := payload["stream"].(bool)
	if !stream {
		result, err := service.Complete(ctx, payload, model)
		if err != nil {
			writeUpstreamError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, result, nil)
		return
	}

	response, err := service.ChatStream(ctx, payload, model)
	if err != nil {
		writeUpstreamError(w, err)
		return
	}
	defer func() { _ = response.Body.Close() }()

	w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache, no-transform")
	w.Header().Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)
	flusher, _ := w.(http.Flusher)
	if flusher != nil {
		flusher.Flush()
	}

	mirror := kilo.NewMirror()
	buffer := make([]byte, 4096)
	for {
		read, readErr := response.Body.Read(buffer)
		if read > 0 {
			if out := mirror.Push(buffer[:read]); len(out) > 0 {
				if _, err := w.Write(out); err != nil {
					return
				}
				if flusher != nil {
					flusher.Flush()
				}
			}
		}
		if readErr != nil {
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
