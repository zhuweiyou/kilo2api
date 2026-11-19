package kilo

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"

	"kilo2api/internal/config"
)

// Service 把配置、上游客户端与模型缓存组合成业务能力。
type Service struct {
	cfg     config.Config
	client  *Client
	catalog *Catalog
}

func NewService(cfg config.Config) (*Service, error) {
	client, err := NewClient(cfg)
	if err != nil {
		return nil, err
	}
	return &Service{cfg: cfg, client: client, catalog: NewCatalog()}, nil
}

func (s *Service) Config() config.Config { return s.cfg }

// FreeModels 返回仅免费模型（/v1/models 用）。
func (s *Service) FreeModels(ctx context.Context) ([]map[string]any, error) {
	items, err := s.catalog.Models(ctx, s.client)
	if err != nil {
		return nil, err
	}
	free := make([]map[string]any, 0, len(items))
	for _, item := range items {
		id, _ := item["id"].(string)
		if IsFreeID(id) || s.catalog.IsFree(id) {
			free = append(free, item)
		}
	}
	return free, nil
}

// ResolveModel 归一化并校验模型；errBody 非空表示需要直接返回该错误。
func (s *Service) ResolveModel(ctx context.Context, payload map[string]any) (model string, errBody map[string]any, status int) {
	raw, _ := payload["model"].(string)
	model = ResolveModelName(raw, DefaultModel)

	if !IsFreeID(model) && !s.catalog.IsFree(model) {
		// 免费但名字里没有 :free 的模型，靠上游 isFree 标记放行；这里主动刷一次。
		_, _ = s.catalog.Models(ctx, s.client)
		if !IsFreeID(model) && !s.catalog.IsFree(model) {
			reason := fmt.Sprintf(
				"model %q requires a Kilo account token (this proxy only serves the anonymous free tier: %s, %s, *:free and anything the gateway marks isFree)",
				model, FreeModel, FreeRouterModel,
			)
			return model, LocalError(reason, "model_not_found"), http.StatusNotFound
		}
	}

	messages, ok := payload["messages"].([]any)
	if !ok || len(messages) == 0 {
		return model, LocalError("messages must be a non-empty array", "invalid_request"), http.StatusBadRequest
	}
	return model, nil, 0
}

// Complete 非流式对话：上游给 JSON 就补字段，给 SSE 就聚合成对象。
func (s *Service) Complete(ctx context.Context, payload map[string]any, model string) (map[string]any, error) {
	body, err := Build(payload, model)
	if err != nil {
		return nil, err
	}
	response, err := s.client.Chat(ctx, body)
	if err != nil {
		return nil, err
	}
	defer func() { _ = response.Body.Close() }()

	raw, err := io.ReadAll(io.LimitReader(response.Body, maxBodyBytes))
	if err != nil {
		return nil, err
	}
	if strings.Contains(response.Header.Get("Content-Type"), "text/event-stream") {
		collector := NewCollector()
		collector.FeedText(string(raw))
		return collector.Value(), nil
	}
	decorated := DecorateJSON(raw)
	var out map[string]any
	if err := json.Unmarshal(decorated, &out); err != nil {
		return nil, fmt.Errorf("upstream returned invalid JSON")
	}
	return out, nil
}

// ChatStream 打开上游流式响应（只返回 200；非 200 已转成 UpstreamError）。
func (s *Service) ChatStream(ctx context.Context, payload map[string]any, model string) (*http.Response, error) {
	body, err := Build(payload, model)
	if err != nil {
		return nil, err
	}
	return s.client.Chat(ctx, body)
}
