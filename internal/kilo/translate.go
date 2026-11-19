package kilo

import (
	"encoding/json"
	"strings"
)

// AnthropicToChat 把 /v1/messages 请求转成 OpenAI chat 请求。
func AnthropicToChat(payload map[string]any) map[string]any {
	chat := map[string]any{}
	for key, value := range payload {
		chat[key] = value
	}
	delete(chat, "system")
	messages := make([]any, 0)
	if system, exists := payload["system"]; exists {
		if text := textOfContent(system); text != "" {
			messages = append(messages, map[string]any{"role": "system", "content": text})
		}
	}
	if input, ok := payload["messages"].([]any); ok {
		for _, item := range input {
			message, ok := item.(map[string]any)
			if !ok {
				continue
			}
			role, _ := message["role"].(string)
			if role == "" {
				role = "user"
			}
			messages = append(messages, map[string]any{"role": role, "content": textOfContent(message["content"])})
		}
	}
	chat["messages"] = messages
	return chat
}

// ChatToAnthropic 把 OpenAI chat 结果转成 Anthropic message 对象。
func ChatToAnthropic(result map[string]any, model string) map[string]any {
	text, stopReason := resultText(result)
	id, _ := result["id"].(string)
	if id == "" {
		id = "msg_kilo2api"
	}
	if model == "" {
		model, _ = result["model"].(string)
	}
	inputTokens, outputTokens := resultUsage(result)
	return map[string]any{
		"id":            id,
		"type":          "message",
		"role":          "assistant",
		"model":         model,
		"content":       []any{map[string]any{"type": "text", "text": text}},
		"stop_reason":   stopReason,
		"stop_sequence": nil,
		"usage":         map[string]any{"input_tokens": inputTokens, "output_tokens": outputTokens},
	}
}

// ResponsesToChat 把 /v1/responses 请求转成 OpenAI chat 请求。
func ResponsesToChat(payload map[string]any) map[string]any {
	chat := map[string]any{"model": payload["model"]}
	if stream, ok := payload["stream"].(bool); ok {
		chat["stream"] = stream
	}
	messages := make([]any, 0)
	if instructions, ok := payload["instructions"].(string); ok && instructions != "" {
		messages = append(messages, map[string]any{"role": "system", "content": instructions})
	}
	switch input := payload["input"].(type) {
	case string:
		messages = append(messages, map[string]any{"role": "user", "content": input})
	case []any:
		for _, item := range input {
			message, ok := item.(map[string]any)
			if !ok {
				continue
			}
			role, _ := message["role"].(string)
			if role == "" {
				role = "user"
			}
			text := textOfContent(message["content"])
			if text == "" {
				if raw, ok := message["text"].(string); ok {
					text = raw
				}
			}
			messages = append(messages, map[string]any{"role": role, "content": text})
		}
	}
	chat["messages"] = messages
	return chat
}

// ChatToResponses 把 OpenAI chat 结果转成 Responses API 对象。
func ChatToResponses(result map[string]any, model string) map[string]any {
	text, _ := resultText(result)
	if model == "" {
		model, _ = result["model"].(string)
	}
	inputTokens, outputTokens := resultUsage(result)
	created, _ := toInt64(result["created"])
	return map[string]any{
		"id":         "resp_kilo2api",
		"object":     "response",
		"created_at": created,
		"status":     "completed",
		"model":      model,
		"output": []any{map[string]any{
			"id":     "msg_kilo2api",
			"type":   "message",
			"status": "completed",
			"role":   "assistant",
			"content": []any{map[string]any{
				"type":        "output_text",
				"text":        text,
				"annotations": []any{},
			}},
		}},
		"usage": map[string]any{
			"input_tokens":  inputTokens,
			"output_tokens": outputTokens,
			"total_tokens":  inputTokens + outputTokens,
		},
	}
}

// AnthropicSSE 把完整结果渲染成一段 Anthropic 流式事件。
func AnthropicSSE(result map[string]any, model string) string {
	message := ChatToAnthropic(result, model)
	text, stopReason := resultText(result)
	_, outputTokens := resultUsage(result)
	var out strings.Builder
	out.WriteString("event: message_start\ndata: " + mustJSON(map[string]any{
		"type":    "message_start",
		"message": map[string]any{"id": message["id"], "type": "message", "role": "assistant", "model": message["model"], "content": []any{}, "usage": map[string]any{"input_tokens": message["usage"].(map[string]any)["input_tokens"], "output_tokens": 0}},
	}) + "\n\n")
	out.WriteString("event: content_block_start\ndata: " + mustJSON(map[string]any{"type": "content_block_start", "index": 0, "content_block": map[string]any{"type": "text", "text": ""}}) + "\n\n")
	if text != "" {
		out.WriteString("event: content_block_delta\ndata: " + mustJSON(map[string]any{"type": "content_block_delta", "index": 0, "delta": map[string]any{"type": "text_delta", "text": text}}) + "\n\n")
	}
	out.WriteString("event: content_block_stop\ndata: " + mustJSON(map[string]any{"type": "content_block_stop", "index": 0}) + "\n\n")
	out.WriteString("event: message_delta\ndata: " + mustJSON(map[string]any{"type": "message_delta", "delta": map[string]any{"stop_reason": stopReason}, "usage": map[string]any{"output_tokens": outputTokens}}) + "\n\n")
	out.WriteString("event: message_stop\ndata: " + mustJSON(map[string]any{"type": "message_stop"}) + "\n\n")
	return out.String()
}

// ResponsesSSE 把完整结果渲染成一段 Responses 流式事件。
func ResponsesSSE(result map[string]any, model string) string {
	response := ChatToResponses(result, model)
	text, _ := resultText(result)
	var out strings.Builder
	out.WriteString("event: response.created\ndata: " + mustJSON(map[string]any{"type": "response.created", "response": response}) + "\n\n")
	if text != "" {
		out.WriteString("event: response.output_text.delta\ndata: " + mustJSON(map[string]any{"type": "response.output_text.delta", "output_index": 0, "content_index": 0, "delta": text}) + "\n\n")
	}
	out.WriteString("event: response.output_text.done\ndata: " + mustJSON(map[string]any{"type": "response.output_text.done", "output_index": 0, "content_index": 0, "text": text}) + "\n\n")
	out.WriteString("event: response.completed\ndata: " + mustJSON(map[string]any{"type": "response.completed", "response": response}) + "\n\n")
	return out.String()
}

func resultText(result map[string]any) (string, string) {
	text := ""
	stopReason := "end_turn"
	choices, ok := result["choices"].([]any)
	if !ok || len(choices) == 0 {
		return text, stopReason
	}
	choice, ok := choices[0].(map[string]any)
	if !ok {
		return text, stopReason
	}
	if message, ok := choice["message"].(map[string]any); ok {
		text, _ = message["content"].(string)
	}
	if reason, ok := choice["finish_reason"].(string); ok {
		switch reason {
		case "length":
			stopReason = "max_tokens"
		case "tool_calls":
			stopReason = "tool_use"
		default:
			stopReason = "end_turn"
		}
	}
	return text, stopReason
}

func resultUsage(result map[string]any) (int64, int64) {
	usage, ok := result["usage"].(map[string]any)
	if !ok {
		return 0, 0
	}
	input, _ := toInt64(usage["prompt_tokens"])
	output, _ := toInt64(usage["completion_tokens"])
	return input, output
}

func textOfContent(value any) string {
	switch raw := value.(type) {
	case string:
		return raw
	case []any:
		var out strings.Builder
		for _, block := range raw {
			object, ok := block.(map[string]any)
			if !ok {
				continue
			}
			if text, ok := object["text"].(string); ok {
				out.WriteString(text)
			}
		}
		return out.String()
	default:
		return ""
	}
}

func mustJSON(value any) string {
	encoded, err := json.Marshal(value)
	if err != nil {
		return "{}"
	}
	return string(encoded)
}
