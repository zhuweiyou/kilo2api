//! 请求整形：把客户端体改成上游能吃的形状。
//!
//! 只做四件事，其余字段一律透传：覆盖 model、补 stream_options、
//! 删本地字段、清洗消息（reasoning_content → reasoning 等）。

use serde_json::{Map, Value};

/// 构造发往上游的请求体。
pub fn build(payload: &Value, model: &str) -> Result<Vec<u8>, serde_json::Error> {
    let mut root: Map<String, Value> = match payload {
        Value::Object(map) => map.clone(),
        _ => Map::new(),
    };
    root.insert("model".to_owned(), Value::String(model.to_owned()));
    root.remove("api_key");
    root.remove("apiKey");
    root.remove("metadata");

    let stream = root.get("stream").and_then(Value::as_bool).unwrap_or(false);
    if stream && !root.contains_key("stream_options") {
        let mut options = Map::new();
        options.insert("include_usage".to_owned(), Value::Bool(true));
        root.insert("stream_options".to_owned(), Value::Object(options));
    }

    if let Some(Value::Array(messages)) = root.get_mut("messages") {
        clean_messages(messages);
    }
    serde_json::to_vec(&Value::Object(root))
}

/// 逐条规整消息：
/// - `reasoning_content` 改名成 `reasoning`，不丢思考内容；
/// - `reasoning` / `reasoning_details` 原样保留；
/// - `content` 缺失且没有 `tool_calls` 时补空串；
/// - `tool_calls[].function.arguments` 是对象就序列化成字符串。
pub fn clean_messages(messages: &mut [Value]) {
    for message in messages.iter_mut() {
        let Some(object) = message.as_object_mut() else {
            continue;
        };
        if let Some(Value::String(reasoning)) = object.get("reasoning_content") {
            if !object.contains_key("reasoning") && !reasoning.is_empty() {
                object.insert("reasoning".to_owned(), Value::String(reasoning.clone()));
            }
        }
        object.remove("reasoning_content");

        let missing_content = match object.get("content") {
            None | Some(Value::Null) => true,
            Some(_) => false,
        };
        if missing_content && !object.contains_key("tool_calls") {
            object.insert("content".to_owned(), Value::String(String::new()));
        }

        if let Some(Value::Array(calls)) = object.get_mut("tool_calls") {
            for call in calls.iter_mut() {
                let Some(arguments) = call
                    .get_mut("function")
                    .and_then(Value::as_object_mut)
                    .and_then(|function| function.get_mut("arguments"))
                else {
                    continue;
                };
                if arguments.is_object() {
                    if let Ok(encoded) = serde_json::to_string(arguments) {
                        *arguments = Value::String(encoded);
                    }
                }
            }
        }
    }
}

#[cfg(test)]
mod tests {
    use super::*;
    use serde_json::json;

    #[test]
    fn adds_model_and_stream_options() {
        let payload = json!({
            "model": "ignored",
            "stream": true,
            "messages": [{"role": "user", "content": "hi"}]
        });
        let body = build(&payload, "kilo-auto/free").unwrap();
        let value: Value = serde_json::from_slice(&body).unwrap();
        assert_eq!(value["model"], "kilo-auto/free");
        assert_eq!(value["stream_options"]["include_usage"], true);
        assert!(
            payload.get("stream_options").is_none(),
            "must not mutate caller payload"
        );
    }

    #[test]
    fn renames_reasoning_and_keeps_details() {
        let payload = json!({
            "messages": [
                {"role": "user", "content": "hi"},
                {
                    "role": "assistant",
                    "content": "ok",
                    "reasoning": "upstream",
                    "reasoning_content": "client mirror",
                    "reasoning_details": [{"type": "reasoning.text", "text": "detail", "index": 0}]
                },
                {"role": "assistant", "reasoning_content": "keep me"}
            ]
        });
        let body = build(&payload, "kilo-auto/free").unwrap();
        let value: Value = serde_json::from_slice(&body).unwrap();
        let messages = value["messages"].as_array().unwrap();
        let third = messages[1].as_object().unwrap();
        assert_eq!(third["reasoning"], "upstream", "existing reasoning wins");
        assert!(!third.contains_key("reasoning_content"));
        assert!(third["reasoning_details"].is_array());

        let fourth = messages[2].as_object().unwrap();
        assert_eq!(fourth["reasoning"], "keep me");
        assert_eq!(fourth["content"], "", "missing content is filled");
    }

    #[test]
    fn stringifies_object_arguments() {
        let payload = json!({
            "messages": [{
                "role": "assistant",
                "tool_calls": [{
                    "id": "call_1",
                    "type": "function",
                    "function": {"name": "run", "arguments": {"cmd": "ls"}}
                }]
            }]
        });
        let body = build(&payload, "kilo-auto/free").unwrap();
        let value: Value = serde_json::from_slice(&body).unwrap();
        let arguments = &value["messages"][0]["tool_calls"][0]["function"]["arguments"];
        assert_eq!(arguments, "{\"cmd\":\"ls\"}");
    }

    #[test]
    fn strips_local_fields_and_keeps_tools() {
        let payload = json!({
            "api_key": "x",
            "metadata": {"a": 1},
            "messages": [{"role": "user", "content": "hi"}],
            "tools": [{"type": "function", "function": {"name": "run", "parameters": {"type": "object"}}}]
        });
        let body = build(&payload, "kilo-auto/free").unwrap();
        let value: Value = serde_json::from_slice(&body).unwrap();
        assert!(value.get("api_key").is_none());
        assert!(value.get("metadata").is_none());
        assert_eq!(value["tools"].as_array().unwrap().len(), 1);
    }
}
