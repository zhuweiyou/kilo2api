package kilo

import (
	"encoding/json"
	"strings"
)

// ParseModels 解析上游 /models，保留标准字段（id/object/created/owned_by/name/
// context_length/architecture/top_provider/supported_parameters），并返回免费 id 列表。
func ParseModels(body []byte) ([]map[string]any, []string, error) {
	var root struct {
		Data []map[string]any `json:"data"`
	}
	if err := json.Unmarshal(body, &root); err != nil {
		return nil, nil, err
	}

	items := make([]map[string]any, 0, len(root.Data))
	free := make([]string, 0)
	for _, entry := range root.Data {
		id, ok := entry["id"].(string)
		if !ok || id == "" {
			continue
		}
		item := map[string]any{
			"id":       id,
			"object":   "model",
			"created":  int64(0),
			"owned_by": "kilo",
		}
		if created, ok := toInt64(entry["created"]); ok {
			item["created"] = created
		}
		if name, ok := entry["name"].(string); ok && name != "" {
			item["name"] = name
		}

		hasContext := false
		if value, ok := toInt64(entry["context_length"]); ok {
			hasContext = true
			item["context_length"] = value
		}
		if arch, ok := entry["architecture"].(map[string]any); ok {
			item["architecture"] = map[string]any{
				"input_modalities":  stringSlice(arch["input_modalities"]),
				"output_modalities": stringSlice(arch["output_modalities"]),
			}
		}
		if top, ok := entry["top_provider"].(map[string]any); ok {
			provider := map[string]any{}
			if value, ok := toInt64(top["context_length"]); ok {
				provider["context_length"] = value
				if !hasContext {
					hasContext = true
					item["context_length"] = value
				}
			}
			if value, ok := toInt64(top["max_completion_tokens"]); ok {
				provider["max_completion_tokens"] = value
			}
			if len(provider) > 0 {
				item["top_provider"] = provider
			}
		}
		if params := stringSlice(entry["supported_parameters"]); len(params) > 0 {
			item["supported_parameters"] = params
		}

		if isFreeEntry(id, entry) {
			free = append(free, id)
		}
		items = append(items, item)
	}
	return items, free, nil
}

func isFreeEntry(id string, entry map[string]any) bool {
	if free, ok := entry["isFree"].(bool); ok {
		return free
	}
	if IsFreeID(id) {
		return true
	}
	pricing, ok := entry["pricing"].(map[string]any)
	if !ok {
		return false
	}
	return isZero(pricing["prompt"]) && isZero(pricing["completion"])
}

func isZero(value any) bool {
	switch raw := value.(type) {
	case nil:
		return true
	case float64:
		return raw == 0
	case string:
		trimmed := strings.TrimSpace(raw)
		return trimmed == "" || trimmed == "0" || trimmed == "0.0"
	default:
		return false
	}
}
