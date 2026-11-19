package kilo

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestIsFreeID(t *testing.T) {
	cases := map[string]bool{
		"kilo-auto/free":              true,
		"openrouter/free":             true,
		"cohere/north-mini-code:free": true,
		"kilo-auto/balanced":          false,
		"anthropic/claude-sonnet-4.5": false,
		"":                            false,
	}
	for id, want := range cases {
		if got := IsFreeID(id); got != want {
			t.Errorf("IsFreeID(%q)=%v want %v", id, got, want)
		}
	}
}

func TestBuildAddsStreamOptionsAndRenamesReasoning(t *testing.T) {
	payload := map[string]any{
		"model":  "ignored",
		"stream": true,
		"messages": []any{
			map[string]any{"role": "assistant", "reasoning_content": "keep me"},
		},
	}
	body, err := Build(payload, "kilo-auto/free")
	if err != nil {
		t.Fatal(err)
	}
	var value map[string]any
	if err := json.Unmarshal(body, &value); err != nil {
		t.Fatal(err)
	}
	if value["model"] != "kilo-auto/free" {
		t.Fatalf("model = %v", value["model"])
	}
	options, _ := value["stream_options"].(map[string]any)
	if options["include_usage"] != true {
		t.Fatalf("stream_options = %v", value["stream_options"])
	}
	message := value["messages"].([]any)[0].(map[string]any)
	if message["reasoning"] != "keep me" {
		t.Fatalf("reasoning = %v", message["reasoning"])
	}
	if _, exists := message["reasoning_content"]; exists {
		t.Fatalf("reasoning_content should be removed")
	}
}

func TestMirrorAddsReasoningContentAcrossChunks(t *testing.T) {
	frame := "data: {\"choices\":[{\"index\":0,\"delta\":{\"content\":\"\",\"reasoning\":\"think\"}}]}\n\n"
	mirror := NewMirror()
	var out strings.Builder
	out.Write(mirror.Push([]byte(frame[:20])))
	out.Write(mirror.Push([]byte(frame[20:])))
	out.Write(mirror.Finish())
	if !strings.Contains(out.String(), "\"reasoning_content\":\"think\"") {
		t.Fatalf("mirror output = %s", out.String())
	}
}

func TestErrorBodyMapsRateLimit(t *testing.T) {
	body := ErrorBody(429, []byte(`{"error":{"message":"slow down"}}`))
	errObj := body["error"].(map[string]any)
	if errObj["type"] != "rate_limit_error" || errObj["code"] != "rate_limit_exceeded" {
		t.Fatalf("error = %#v", errObj)
	}
}
