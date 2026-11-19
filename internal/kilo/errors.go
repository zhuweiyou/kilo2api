package kilo

import (
	"encoding/json"
	"fmt"
	"strings"
)

// UpstreamError 表示上游非 200（保留状态码、正文与 Retry-After）。
type UpstreamError struct {
	Status     int
	Body       []byte
	RetryAfter string
}

func (e *UpstreamError) Error() string {
	return fmt.Sprintf("upstream HTTP %d: %s", e.Status, strings.TrimSpace(string(e.Body)))
}

func statusText(status int) string {
	switch status {
	case 400:
		return "Bad Request"
	case 401:
		return "Unauthorized"
	case 402:
		return "Payment Required"
	case 403:
		return "Forbidden"
	case 404:
		return "Not Found"
	case 408:
		return "Request Timeout"
	case 429:
		return "Too Many Requests"
	case 500:
		return "Internal Server Error"
	case 502:
		return "Bad Gateway"
	case 503:
		return "Service Unavailable"
	case 504:
		return "Gateway Timeout"
	default:
		return "Upstream error"
	}
}

func parseUpstream(body []byte) (message, code string) {
	var value map[string]any
	if err := json.Unmarshal(body, &value); err != nil {
		return strings.TrimSpace(string(body)), ""
	}
	if errObj, ok := value["error"].(map[string]any); ok {
		if text, ok := errObj["message"].(string); ok {
			message = text
		}
		switch raw := errObj["code"].(type) {
		case string:
			code = raw
		case float64:
			code = fmt.Sprintf("%.0f", raw)
		}
		if code == "" {
			if text, ok := errObj["type"].(string); ok {
				code = text
			}
		}
	}
	if message == "" {
		if text, ok := value["message"].(string); ok {
			message = text
		}
	}
	if code == "" {
		if text, ok := value["error_type"].(string); ok {
			code = text
		}
	}
	return message, code
}

func normalizeCode(status int, upstream string) string {
	switch strings.ToLower(upstream) {
	case "paid_model_auth_required", "authentication_required", "invalid_token":
		return "upstream_auth_error"
	case "":
		switch {
		case status == 429:
			return "rate_limit_exceeded"
		case status >= 401 && status <= 403:
			return "upstream_auth_error"
		case status == 404:
			return "model_not_found"
		case status >= 400 && status <= 499:
			return "upstream_invalid_request"
		default:
			return "upstream_error"
		}
	default:
		return strings.ToLower(upstream)
	}
}

// ErrorBody 把上游非 2xx 转成 OpenAI 风格错误体。
func ErrorBody(status int, body []byte) map[string]any {
	message, code := parseUpstream(body)
	if message == "" {
		message = fmt.Sprintf("Upstream returned %d %s", status, statusText(status))
	}
	kind := "upstream_error"
	switch {
	case status == 429:
		kind = "rate_limit_error"
	case status >= 401 && status <= 403:
		kind = "authentication_error"
	case status >= 400 && status <= 499:
		kind = "invalid_request_error"
	}
	return map[string]any{"error": map[string]any{"message": message, "type": kind, "code": normalizeCode(status, code)}}
}

// LocalError 是本地校验错误体。
func LocalError(message, code string) map[string]any {
	return map[string]any{"error": map[string]any{"message": message, "type": "invalid_request_error", "code": code}}
}

// TransportError 是传输层失败（连不上、超时等）。
func TransportError(message string) map[string]any {
	return map[string]any{"error": map[string]any{"message": "Upstream error: " + message, "type": "upstream_error", "code": "upstream_error"}}
}
