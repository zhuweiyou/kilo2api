package kilo

import "strings"

// FreeModel 是默认的免费自动路由模型。
const (
	FreeModel       = "kilo-auto/free"
	FreeRouterModel = "openrouter/free"
	DefaultModel    = FreeModel
)

// IsFreeID 是静态免费规则：kilo-auto/free、openrouter/free、*:free。
func IsFreeID(model string) bool {
	id := strings.ToLower(strings.TrimSpace(model))
	return id != "" && (id == FreeModel || id == FreeRouterModel || strings.HasSuffix(id, ":free"))
}

// Alias 把常见别名映射到免费自动路由。
func Alias(model string) (string, bool) {
	switch strings.ToLower(strings.TrimSpace(model)) {
	case "auto", "free", "kilo", "kilo-auto", "kilo-code", "default", "kilo/default":
		return FreeModel, true
	default:
		return "", false
	}
}

// ResolveModelName 归一化模型名：空值用默认模型，别名映射到免费通道。
func ResolveModelName(model, fallback string) string {
	raw := strings.TrimSpace(model)
	if raw == "" {
		raw = fallback
	}
	if alias, ok := Alias(raw); ok {
		return alias
	}
	return raw
}
