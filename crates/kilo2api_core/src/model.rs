//! 上游模型列表解析与免费判定。上游每条自带 `isFree`，优先用它；
//! 没有该字段才退回“静态规则 / 价格全 0”。

use serde_json::{Map, Value};

use crate::gate::is_free_id;

#[derive(Debug, Clone, PartialEq, Eq)]
pub struct ModelInfo {
    pub id: String,
    pub name: Option<String>,
    pub created: i64,
    pub free: bool,
}

pub fn parse_models(body: &[u8]) -> Result<Vec<ModelInfo>, serde_json::Error> {
    let value: Value = serde_json::from_slice(body)?;
    let Some(data) = value.get("data").and_then(Value::as_array) else {
        return Ok(Vec::new());
    };
    let mut models = Vec::with_capacity(data.len());
    for entry in data {
        let Some(item) = entry.as_object() else {
            continue;
        };
        let Some(id) = item.get("id").and_then(Value::as_str) else {
            continue;
        };
        models.push(ModelInfo {
            id: id.to_owned(),
            name: item.get("name").and_then(Value::as_str).map(str::to_owned),
            created: item.get("created").and_then(Value::as_i64).unwrap_or(0),
            free: is_free_entry(id, item),
        });
    }
    Ok(models)
}

fn is_free_entry(id: &str, item: &Map<String, Value>) -> bool {
    if let Some(Value::Bool(flag)) = item.get("isFree") {
        return *flag;
    }
    if is_free_id(id) {
        return true;
    }
    match item.get("pricing").and_then(Value::as_object) {
        Some(pricing) => is_zero(pricing.get("prompt")) && is_zero(pricing.get("completion")),
        None => false,
    }
}

fn is_zero(value: Option<&Value>) -> bool {
    match value {
        None | Some(Value::Null) => true,
        Some(Value::Number(number)) => number.as_f64().map(|value| value == 0.0).unwrap_or(false),
        Some(Value::String(text)) => text
            .trim()
            .parse::<f64>()
            .map(|value| value == 0.0)
            .unwrap_or(false),
        Some(_) => false,
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn parses_and_prefers_is_free() {
        let body = br#"{"data":[
            {"id":"kilo-auto/free","name":"Auto Free","created":1,"isFree":true},
            {"id":"stealth/glyph-cluster","isFree":true},
            {"id":"google/lyria-3-pro-preview","isFree":false,"pricing":{"prompt":"0","completion":"0"}},
            {"id":"anthropic/claude-sonnet-4.5","pricing":{"prompt":"0.000003","completion":"0.000015"}},
            {"id":"cohere/north-mini-code:free"}
        ]}"#;
        let models = parse_models(body).unwrap();
        assert_eq!(models.len(), 5);
        assert!(models[0].free);
        assert!(models[1].free, "upstream isFree flag must win");
        assert!(!models[2].free, "explicit isFree=false beats zero pricing");
        assert!(!models[3].free);
        assert!(models[4].free, ":free suffix is free");
        assert_eq!(models[0].name.as_deref(), Some("Auto Free"));
        assert_eq!(models[0].created, 1);
    }

    #[test]
    fn empty_or_broken_lists_are_safe() {
        assert!(parse_models(br#"{"data":[]}"#).unwrap().is_empty());
        assert!(parse_models(br#"{}"#).unwrap().is_empty());
        assert!(parse_models(b"not json").is_err());
    }
}
