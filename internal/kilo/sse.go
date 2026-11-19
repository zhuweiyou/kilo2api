package kilo

import (
	"bytes"
	"encoding/json"
	"sort"
	"strings"
)

// Mirror 逐帧把 reasoning 镜像成 reasoning_content，跨 chunk 边界安全。
type Mirror struct {
	buffer []byte
	done   bool
}

func NewMirror() *Mirror { return &Mirror{} }

func (m *Mirror) Done() bool { return m.done }

// Push 送入一段上游字节，返回应写给客户端的字节。
func (m *Mirror) Push(chunk []byte) []byte {
	if m.done {
		return nil
	}
	m.buffer = append(m.buffer, chunk...)
	var out bytes.Buffer
	for {
		index := bytes.IndexByte(m.buffer, '\n')
		if index < 0 {
			break
		}
		line := m.buffer[:index+1]
		m.buffer = m.buffer[index+1:]
		m.handleLine(line, &out)
		if m.done {
			break
		}
	}
	return out.Bytes()
}

// Finish 结束流：把没有换行结尾的残余行补出去。
func (m *Mirror) Finish() []byte {
	var out bytes.Buffer
	if !m.done && len(m.buffer) > 0 {
		line := m.buffer
		m.buffer = nil
		m.handleLine(line, &out)
	}
	return out.Bytes()
}

func (m *Mirror) handleLine(line []byte, out *bytes.Buffer) {
	trimmed := strings.TrimRight(string(line), "\r\n")
	switch {
	case strings.HasPrefix(trimmed, "data:"):
		payload := strings.TrimSpace(trimmed[5:])
		if payload == "" {
			return
		}
		if payload == "[DONE]" {
			out.WriteString("data: [DONE]\n\n")
			m.done = true
			return
		}
		if rewritten, ok := mirrorPayload(payload); ok {
			out.WriteString("data: " + rewritten + "\n\n")
		} else {
			out.WriteString("data: " + payload + "\n\n")
		}
	case trimmed == "":
		// 上游帧分隔空行，忽略（我们自己补 \n\n）。
	default:
		out.WriteString(trimmed + "\n")
	}
}

func mirrorPayload(payload string) (string, bool) {
	var value map[string]any
	if err := json.Unmarshal([]byte(payload), &value); err != nil {
		return "", false
	}
	choices, ok := value["choices"].([]any)
	if !ok {
		return "", false
	}
	changed := false
	for _, choice := range choices {
		choiceObject, ok := choice.(map[string]any)
		if !ok {
			continue
		}
		delta, ok := choiceObject["delta"].(map[string]any)
		if !ok {
			continue
		}
		reasoning, ok := delta["reasoning"].(string)
		if !ok || reasoning == "" {
			continue
		}
		if _, exists := delta["reasoning_content"]; exists {
			continue
		}
		delta["reasoning_content"] = reasoning
		changed = true
	}
	if !changed {
		return "", false
	}
	encoded, err := json.Marshal(value)
	if err != nil {
		return "", false
	}
	return string(encoded), true
}

type callAccum struct {
	id        string
	name      string
	arguments string
}

// Collector 把 SSE 帧聚合成非流式响应对象。
type Collector struct {
	id        string
	model     string
	created   int64
	content   string
	reasoning string
	finish    string
	usage     any
	calls     map[int]*callAccum
}

func NewCollector() *Collector {
	return &Collector{calls: map[int]*callAccum{}}
}

func (c *Collector) FeedText(text string) {
	for _, line := range strings.Split(text, "\n") {
		if !strings.HasPrefix(line, "data:") {
			continue
		}
		payload := strings.TrimSpace(line[5:])
		if payload == "" {
			continue
		}
		c.Push(payload)
	}
}

func (c *Collector) Push(payload string) {
	if payload == "[DONE]" {
		return
	}
	var root map[string]any
	if err := json.Unmarshal([]byte(payload), &root); err != nil {
		return
	}
	if c.id == "" {
		if text, ok := root["id"].(string); ok {
			c.id = text
		}
	}
	if c.model == "" {
		if text, ok := root["model"].(string); ok {
			c.model = text
		}
	}
	if c.created == 0 {
		if value, ok := toInt64(root["created"]); ok {
			c.created = value
		}
	}
	if usage, exists := root["usage"]; exists && usage != nil {
		c.usage = usage
	}
	choices, ok := root["choices"].([]any)
	if !ok {
		return
	}
	for _, choice := range choices {
		choiceObject, ok := choice.(map[string]any)
		if !ok {
			continue
		}
		if reason, ok := choiceObject["finish_reason"].(string); ok && reason != "" {
			c.finish = reason
		}
		delta, ok := choiceObject["delta"].(map[string]any)
		if !ok {
			continue
		}
		if text, ok := delta["content"].(string); ok {
			c.content += text
		}
		for _, key := range []string{"reasoning", "reasoning_content"} {
			if text, ok := delta[key].(string); ok {
				c.reasoning += text
			}
		}
		toolCalls, ok := delta["tool_calls"].([]any)
		if !ok {
			continue
		}
		for _, call := range toolCalls {
			callObject, ok := call.(map[string]any)
			if !ok {
				continue
			}
			index := 0
			if value, ok := toInt64(callObject["index"]); ok {
				index = int(value)
			}
			entry := c.calls[index]
			if entry == nil {
				entry = &callAccum{}
				c.calls[index] = entry
			}
			if entry.id == "" {
				if text, ok := callObject["id"].(string); ok {
					entry.id = text
				}
			}
			fn, ok := callObject["function"].(map[string]any)
			if !ok {
				continue
			}
			if entry.name == "" {
				if text, ok := fn["name"].(string); ok {
					entry.name = text
				}
			}
			if text, ok := fn["arguments"].(string); ok {
				entry.arguments += text
			}
		}
	}
}

func (c *Collector) Value() map[string]any {
	message := map[string]any{"role": "assistant", "content": c.content}
	if c.reasoning != "" {
		message["reasoning_content"] = c.reasoning
	}
	if len(c.calls) > 0 {
		indexes := make([]int, 0, len(c.calls))
		for index := range c.calls {
			indexes = append(indexes, index)
		}
		sort.Ints(indexes)
		calls := make([]any, 0, len(indexes))
		for _, index := range indexes {
			entry := c.calls[index]
			calls = append(calls, map[string]any{
				"id":       entry.id,
				"type":     "function",
				"function": map[string]any{"name": entry.name, "arguments": entry.arguments},
			})
		}
		message["tool_calls"] = calls
	}
	finish := c.finish
	if finish == "" {
		if _, hasCalls := message["tool_calls"]; hasCalls {
			finish = "tool_calls"
		} else {
			finish = "stop"
		}
	}
	id := c.id
	if id == "" {
		id = "chatcmpl-kilo2api"
	}
	created := c.created
	if created < 0 {
		created = 0
	}
	result := map[string]any{
		"id":      id,
		"object":  "chat.completion",
		"created": created,
		"model":   c.model,
		"choices": []any{map[string]any{"index": 0, "message": message, "finish_reason": finish}},
	}
	if c.usage != nil {
		result["usage"] = c.usage
	}
	return result
}

// DecorateJSON 给非流式响应补 message.reasoning_content；无改动则原样返回。
func DecorateJSON(raw []byte) []byte {
	var value map[string]any
	if err := json.Unmarshal(raw, &value); err != nil {
		return raw
	}
	choices, ok := value["choices"].([]any)
	if !ok {
		return raw
	}
	changed := false
	for _, choice := range choices {
		choiceObject, ok := choice.(map[string]any)
		if !ok {
			continue
		}
		message, ok := choiceObject["message"].(map[string]any)
		if !ok {
			continue
		}
		reasoning, ok := message["reasoning"].(string)
		if !ok || reasoning == "" {
			continue
		}
		if _, exists := message["reasoning_content"]; exists {
			continue
		}
		message["reasoning_content"] = reasoning
		changed = true
	}
	if !changed {
		return raw
	}
	encoded, err := json.Marshal(value)
	if err != nil {
		return raw
	}
	return encoded
}
