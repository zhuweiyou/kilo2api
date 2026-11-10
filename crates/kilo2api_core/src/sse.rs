//! SSE 处理：逐帧转发时把 `reasoning` 镜像成 `reasoning_content`，
//! 以及把上游流聚合成非流式对象。

use std::collections::BTreeMap;

use serde_json::{Map, Value};

/// 流式帧改写器：保留未完成的半帧，跨 chunk 边界安全。
#[derive(Default)]
pub struct SseMirror {
    buffer: Vec<u8>,
    done: bool,
}

impl SseMirror {
    pub fn new() -> Self {
        Self::default()
    }

    pub fn is_done(&self) -> bool {
        self.done
    }

    /// 送入一段上游字节，返回应写给客户端的字节。
    pub fn push(&mut self, chunk: &[u8]) -> Vec<u8> {
        let mut out = Vec::with_capacity(chunk.len() + 32);
        if self.done {
            return out;
        }
        self.buffer.extend_from_slice(chunk);
        while let Some(index) = self.buffer.iter().position(|byte| *byte == b'\n') {
            let line: Vec<u8> = self.buffer.drain(..=index).collect();
            self.handle_line(&line, &mut out);
        }
        out
    }

    /// 结束流：把没有换行结尾的残余行补出去。
    pub fn finish(&mut self) -> Vec<u8> {
        let mut out = Vec::new();
        if !self.done && !self.buffer.is_empty() {
            let line = std::mem::take(&mut self.buffer);
            self.handle_line(&line, &mut out);
        }
        out
    }

    fn handle_line(&mut self, line: &[u8], out: &mut Vec<u8>) {
        let text = String::from_utf8_lossy(line);
        let trimmed = text.trim_end_matches(['\r', '\n']);
        if let Some(payload) = trimmed.strip_prefix("data:") {
            let payload = payload.trim();
            if payload.is_empty() {
                return;
            }
            if payload == "[DONE]" {
                out.extend_from_slice(b"data: [DONE]\n\n");
                self.done = true;
                return;
            }
            match mirror_payload(payload) {
                Some(rewritten) => {
                    out.extend_from_slice(b"data: ");
                    out.extend_from_slice(rewritten.as_bytes());
                    out.extend_from_slice(b"\n\n");
                }
                None => {
                    out.extend_from_slice(b"data: ");
                    out.extend_from_slice(payload.as_bytes());
                    out.extend_from_slice(b"\n\n");
                }
            }
        } else if trimmed.is_empty() {
            // 上游的帧分隔空行；我们自己补 \n\n，这里忽略。
        } else {
            // 注释行（`: KILO PROCESSING`）等原样透传，保持上游节奏。
            out.extend_from_slice(trimmed.as_bytes());
            out.push(b'\n');
        }
    }
}

/// 给单帧的每个 delta 补 `reasoning_content`；没有改动返回 `None`。
pub fn mirror_payload(payload: &str) -> Option<String> {
    let mut value: Value = serde_json::from_str(payload).ok()?;
    if !mirror_value(&mut value) {
        return None;
    }
    serde_json::to_string(&value).ok()
}

fn mirror_value(value: &mut Value) -> bool {
    let Some(choices) = value.get_mut("choices").and_then(Value::as_array_mut) else {
        return false;
    };
    let mut changed = false;
    for choice in choices.iter_mut() {
        let Some(delta) = choice.get_mut("delta").and_then(Value::as_object_mut) else {
            continue;
        };
        let Some(reasoning) = delta
            .get("reasoning")
            .and_then(Value::as_str)
            .map(str::to_owned)
        else {
            continue;
        };
        if reasoning.is_empty() || delta.contains_key("reasoning_content") {
            continue;
        }
        delta.insert("reasoning_content".to_owned(), Value::String(reasoning));
        changed = true;
    }
    changed
}

#[derive(Default)]
struct CallAccum {
    id: String,
    name: String,
    arguments: String,
}

/// 把 SSE 帧聚合成一个非流式响应对象。
#[derive(Default)]
pub struct SseCollector {
    id: Option<String>,
    model: Option<String>,
    created: i64,
    content: String,
    reasoning: String,
    finish: Option<String>,
    usage: Option<Value>,
    calls: BTreeMap<i64, CallAccum>,
}

impl SseCollector {
    pub fn new() -> Self {
        Self::default()
    }

    /// 送入完整 SSE 文本（非流式兜底用：上游给了 `text/event-stream` 但我们不流向客户端）。
    pub fn feed_text(&mut self, text: &str) {
        for line in text.lines() {
            let Some(payload) = line.strip_prefix("data:") else {
                continue;
            };
            let payload = payload.trim();
            if payload.is_empty() {
                continue;
            }
            self.push(payload);
        }
    }

    /// 送入一帧的 payload（不含 `data:` 前缀）。
    pub fn push(&mut self, payload: &str) {
        if payload == "[DONE]" {
            return;
        }
        let Ok(value) = serde_json::from_str::<Value>(payload) else {
            return;
        };
        if self.id.is_none() {
            self.id = value.get("id").and_then(Value::as_str).map(str::to_owned);
        }
        if self.model.is_none() {
            self.model = value
                .get("model")
                .and_then(Value::as_str)
                .map(str::to_owned);
        }
        if self.created == 0 {
            self.created = value.get("created").and_then(Value::as_i64).unwrap_or(0);
        }
        if let Some(usage) = value.get("usage").filter(|usage| !usage.is_null()) {
            self.usage = Some(usage.clone());
        }
        let Some(choices) = value.get("choices").and_then(Value::as_array) else {
            return;
        };
        for choice in choices {
            if let Some(reason) = choice.get("finish_reason").and_then(Value::as_str) {
                if !reason.is_empty() {
                    self.finish = Some(reason.to_owned());
                }
            }
            let Some(delta) = choice.get("delta") else {
                continue;
            };
            if let Some(text) = delta.get("content").and_then(Value::as_str) {
                self.content.push_str(text);
            }
            for key in ["reasoning", "reasoning_content"] {
                if let Some(text) = delta.get(key).and_then(Value::as_str) {
                    self.reasoning.push_str(text);
                }
            }
            let Some(calls) = delta.get("tool_calls").and_then(Value::as_array) else {
                continue;
            };
            for call in calls {
                let index = call.get("index").and_then(Value::as_i64).unwrap_or(0);
                let entry = self.calls.entry(index).or_default();
                if entry.id.is_empty() {
                    if let Some(id) = call.get("id").and_then(Value::as_str) {
                        entry.id = id.to_owned();
                    }
                }
                let Some(function) = call.get("function") else {
                    continue;
                };
                if entry.name.is_empty() {
                    if let Some(name) = function.get("name").and_then(Value::as_str) {
                        entry.name = name.to_owned();
                    }
                }
                if let Some(arguments) = function.get("arguments").and_then(Value::as_str) {
                    entry.arguments.push_str(arguments);
                }
            }
        }
    }

    pub fn into_value(mut self) -> Value {
        let mut message = Map::new();
        message.insert("role".to_owned(), Value::String("assistant".to_owned()));
        message.insert("content".to_owned(), Value::String(self.content));
        if !self.reasoning.is_empty() {
            message.insert(
                "reasoning_content".to_owned(),
                Value::String(self.reasoning),
            );
        }
        if !self.calls.is_empty() {
            let mut calls = Vec::with_capacity(self.calls.len());
            for (_, call) in std::mem::take(&mut self.calls) {
                calls.push(serde_json::json!({
                    "id": call.id,
                    "type": "function",
                    "function": {"name": call.name, "arguments": call.arguments}
                }));
            }
            message.insert("tool_calls".to_owned(), Value::Array(calls));
        }
        if self.finish.is_none() {
            self.finish = Some(if message.contains_key("tool_calls") {
                "tool_calls".to_owned()
            } else {
                "stop".to_owned()
            });
        }
        let choice = serde_json::json!({
            "index": 0,
            "message": Value::Object(message),
            "finish_reason": self.finish.unwrap_or_else(|| "stop".to_owned())
        });
        let mut result = Map::new();
        result.insert(
            "id".to_owned(),
            Value::String(self.id.unwrap_or_else(|| "chatcmpl-kilo2api".to_owned())),
        );
        result.insert(
            "object".to_owned(),
            Value::String("chat.completion".to_owned()),
        );
        result.insert("created".to_owned(), Value::from(self.created.max(0)));
        result.insert(
            "model".to_owned(),
            Value::String(self.model.unwrap_or_default()),
        );
        result.insert("choices".to_owned(), Value::Array(vec![choice]));
        if let Some(usage) = self.usage {
            result.insert("usage".to_owned(), usage);
        }
        Value::Object(result)
    }
}

/// 给非流式响应补 `message.reasoning_content`；没有改动则原样返回。
pub fn decorate_json(raw: &[u8]) -> Result<Vec<u8>, serde_json::Error> {
    let mut value: Value = serde_json::from_slice(raw)?;
    let mut changed = false;
    if let Some(choices) = value.get_mut("choices").and_then(Value::as_array_mut) {
        for choice in choices.iter_mut() {
            let Some(message) = choice.get_mut("message").and_then(Value::as_object_mut) else {
                continue;
            };
            let Some(reasoning) = message
                .get("reasoning")
                .and_then(Value::as_str)
                .map(str::to_owned)
            else {
                continue;
            };
            if reasoning.is_empty() || message.contains_key("reasoning_content") {
                continue;
            }
            message.insert("reasoning_content".to_owned(), Value::String(reasoning));
            changed = true;
        }
    }
    if !changed {
        return Ok(raw.to_vec());
    }
    serde_json::to_vec(&value)
}

#[cfg(test)]
mod tests {
    use super::*;

    const FRAME_REASONING: &str = "data: {\"id\":\"gen-1\",\"object\":\"chat.completion.chunk\",\"model\":\"m\",\"choices\":[{\"index\":0,\"delta\":{\"content\":\"\",\"reasoning\":\"think\"},\"finish_reason\":null}]}\n\n";

    #[test]
    fn mirrors_reasoning_and_done() {
        let mut mirror = SseMirror::new();
        let mut out = Vec::new();
        out.extend(mirror.push(b": KILO PROCESSING\n\n"));
        out.extend(mirror.push(FRAME_REASONING.as_bytes()));
        out.extend(mirror.push(b"data: [DONE]\n\n"));
        let text = String::from_utf8(out).unwrap();
        assert!(text.contains("\"reasoning_content\":\"think\""));
        assert!(text.contains(": KILO PROCESSING"));
        assert!(text.trim_end().ends_with("data: [DONE]"));
        assert!(mirror.is_done());
    }

    #[test]
    fn survives_arbitrary_byte_splits() {
        let mut sent = Vec::new();
        for split in 0..FRAME_REASONING.len() {
            let mut mirror = SseMirror::new();
            let mut out = Vec::new();
            out.extend(mirror.push(&FRAME_REASONING.as_bytes()[..split]));
            out.extend(mirror.push(&FRAME_REASONING.as_bytes()[split..]));
            out.extend(mirror.finish());
            sent.push(String::from_utf8(out).unwrap());
        }
        assert!(
            sent.iter()
                .all(|text| text.contains("\"reasoning_content\":\"think\""))
        );
    }

    #[test]
    fn keeps_plain_frames_untouched() {
        let frame = "data: {\"choices\":[{\"index\":0,\"delta\":{\"content\":\"hi\"}}]}\n\n";
        let mut mirror = SseMirror::new();
        let text = String::from_utf8(mirror.push(frame.as_bytes())).unwrap();
        assert!(text.contains("\"content\":\"hi\""));
        assert!(!text.contains("reasoning_content"));
    }

    #[test]
    fn collects_stream_into_object() {
        let mut collector = SseCollector::new();
        collector.feed_text(
            "data: {\"id\":\"gen-1\",\"model\":\"m\",\"created\":7,\"choices\":[{\"index\":0,\"delta\":{\"reasoning\":\"why\"}}]}\n\n\
             data: {\"choices\":[{\"index\":0,\"delta\":{\"content\":\"pong\"},\"finish_reason\":\"stop\"}],\"usage\":{\"total_tokens\":5}}\n\n\
             data: [DONE]\n\n",
        );
        let value = collector.into_value();
        assert_eq!(value["choices"][0]["message"]["content"], "pong");
        assert_eq!(value["choices"][0]["message"]["reasoning_content"], "why");
        assert_eq!(value["id"], "gen-1");
        assert_eq!(value["usage"]["total_tokens"], 5);
        assert_eq!(value["created"], 7);
    }

    #[test]
    fn collects_tool_calls() {
        let mut collector = SseCollector::new();
        collector.feed_text(
            "data: {\"choices\":[{\"index\":0,\"delta\":{\"tool_calls\":[{\"index\":0,\"id\":\"call_1\",\"function\":{\"name\":\"run\",\"arguments\":\"{\\\"cmd\\\":\"}}]}}]}\n\n\
             data: {\"choices\":[{\"index\":0,\"delta\":{\"tool_calls\":[{\"index\":0,\"function\":{\"arguments\":\"\\\"ls\\\"}\"}}]},\"finish_reason\":\"tool_calls\"}]}\n\n",
        );
        let value = collector.into_value();
        let call = &value["choices"][0]["message"]["tool_calls"][0];
        assert_eq!(call["function"]["name"], "run");
        assert_eq!(call["function"]["arguments"], "{\"cmd\":\"ls\"}");
        assert_eq!(value["choices"][0]["finish_reason"], "tool_calls");
    }

    #[test]
    fn decorates_non_stream_json() {
        let raw = br#"{"id":"x","choices":[{"index":0,"message":{"role":"assistant","content":"hi","reasoning":"because"},"finish_reason":"stop"}]}"#;
        let out = decorate_json(raw).unwrap();
        let value: Value = serde_json::from_slice(&out).unwrap();
        assert_eq!(
            value["choices"][0]["message"]["reasoning_content"],
            "because"
        );

        let plain = br#"{"id":"x","choices":[{"index":0,"message":{"content":"hi"},"finish_reason":"stop"}]}"#;
        assert_eq!(decorate_json(plain).unwrap(), plain.to_vec());
    }
}
