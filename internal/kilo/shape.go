package kilo

import "encoding/json"

// Build 构造发往上游的请求体：覆盖 model、补 stream_options、删本地字段、清洗消息。
func Build(payload map[string]any, model string) ([]byte, error) {
	cloned, err := deepClone(payload)
	if err != nil {
		return nil, err
	}
	cloned["model"] = model
	delete(cloned, "api_key")
	delete(cloned, "apiKey")
	delete(cloned, "metadata")

	if stream, ok := cloned["stream"].(bool); ok && stream {
		if _, exists := cloned["stream_options"]; !exists {
			cloned["stream_options"] = map[string]any{"include_usage": true}
		}
	}

	if messages, ok := cloned["messages"].([]any); ok {
		cleanMessages(messages)
	}
	return json.Marshal(cloned)
}

func deepClone(payload map[string]any) (map[string]any, error) {
	raw, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}
	var cloned map[string]any
	if err := json.Unmarshal(raw, &cloned); err != nil {
		return nil, err
	}
	if cloned == nil {
		cloned = map[string]any{}
	}
	return cloned, nil
}

func cleanMessages(messages []any) {
	for _, message := range messages {
		object, ok := message.(map[string]any)
		if !ok {
			continue
		}
		if reasoning, ok := object["reasoning_content"].(string); ok {
			if _, exists := object["reasoning"]; !exists && reasoning != "" {
				object["reasoning"] = reasoning
			}
		}
		delete(object, "reasoning_content")

		content, hasContent := object["content"]
		if !hasContent || content == nil {
			if _, hasCalls := object["tool_calls"]; !hasCalls {
				object["content"] = ""
			}
		}

		if calls, ok := object["tool_calls"].([]any); ok {
			for _, call := range calls {
				callObject, ok := call.(map[string]any)
				if !ok {
					continue
				}
				fn, ok := callObject["function"].(map[string]any)
				if !ok {
					continue
				}
				if arguments, ok := fn["arguments"].(map[string]any); ok {
					if encoded, err := json.Marshal(arguments); err == nil {
						fn["arguments"] = string(encoded)
					}
				}
			}
		}
	}
}
