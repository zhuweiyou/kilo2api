//! 模型闸门：别名归一化 + 免费/付费判断。静态规则之外还要问上游 `isFree`，
//! 因为像 `stealth/glyph-cluster` 这类模型名字里没有 `:free` 后缀但确实免费。

use std::sync::Arc;

use serde_json::Value;

pub const FREE_MODEL: &str = "kilo-auto/free";
pub const FREE_ROUTER_MODEL: &str = "openrouter/free";

/// 静态免费规则。
pub fn is_free_id(model: &str) -> bool {
    let id = model.trim().to_ascii_lowercase();
    !id.is_empty() && (id == FREE_MODEL || id == FREE_ROUTER_MODEL || id.ends_with(":free"))
}

/// 常见别名 → 免费自动路由。
pub fn alias(model: &str) -> Option<&'static str> {
    match model.trim().to_ascii_lowercase().as_str() {
        "auto" | "free" | "kilo" | "kilo-auto" | "kilo-code" | "default" | "kilo/default" => {
            Some(FREE_MODEL)
        }
        _ => None,
    }
}

/// 归一化模型名：空值用默认模型，别名映射到免费通道。
pub fn resolve_model_name(model: &str, default: &str) -> String {
    let raw = if model.trim().is_empty() {
        default
    } else {
        model.trim()
    };
    alias(raw)
        .map(str::to_owned)
        .unwrap_or_else(|| raw.to_owned())
}

/// 闸门拒绝的原因；`model_not_found` 决定 HTTP 回 404 还是 400。
#[derive(Debug, Clone)]
pub struct GateError {
    pub model: String,
    pub reason: String,
    pub model_not_found: bool,
}

/// 上游 `isFree` 查询回调（带缓存）。
pub type FreeCheck = Arc<dyn Fn(&str) -> bool + Send + Sync>;

pub struct Gate {
    pub free_only: bool,
    pub default_model: String,
    /// 查上游 `isFree`（带缓存）；`None` 时只按静态规则判断。
    pub known_free: Option<FreeCheck>,
}

impl Gate {
    pub fn new(free_only: bool, default_model: impl Into<String>) -> Self {
        Self {
            free_only,
            default_model: default_model.into(),
            known_free: None,
        }
    }

    /// 静态规则优先，其次问上游标记。
    pub fn allows(&self, model: &str) -> bool {
        if is_free_id(model) {
            return true;
        }
        match &self.known_free {
            Some(check) => check(model),
            None => false,
        }
    }

    /// 解析并校验请求里的模型；`Err` 带拒绝原因与 404/400 语义。
    pub fn resolve(&self, payload: &Value) -> Result<String, GateError> {
        let raw = payload
            .get("model")
            .and_then(Value::as_str)
            .unwrap_or_default();
        let model = resolve_model_name(raw, &self.default_model);
        if self.free_only && !self.allows(&model) {
            return Err(GateError {
                reason: format!(
                    "model {model:?} requires a Kilo account token (this proxy only serves the anonymous free tier: {FREE_MODEL}, {FREE_ROUTER_MODEL}, *:free and anything the gateway marks isFree)"
                ),
                model,
                model_not_found: true,
            });
        }
        let has_messages = payload
            .get("messages")
            .and_then(Value::as_array)
            .map(|messages| !messages.is_empty())
            .unwrap_or(false);
        if !has_messages {
            return Err(GateError {
                model,
                reason: "messages must be a non-empty array".to_owned(),
                model_not_found: false,
            });
        }
        Ok(model)
    }
}

#[cfg(test)]
mod tests {
    use super::*;
    use serde_json::json;

    #[test]
    fn static_free_rules() {
        assert!(is_free_id("kilo-auto/free"));
        assert!(is_free_id("openrouter/free"));
        assert!(is_free_id("cohere/north-mini-code:free"));
        assert!(!is_free_id("kilo-auto/balanced"));
        assert!(!is_free_id("anthropic/claude-sonnet-4.5"));
        assert!(!is_free_id(""));
    }

    #[test]
    fn aliases_resolve() {
        assert_eq!(resolve_model_name("auto", "x"), FREE_MODEL);
        assert_eq!(resolve_model_name("FREE", "x"), FREE_MODEL);
        assert_eq!(resolve_model_name("", "kilo-auto/free"), FREE_MODEL);
        assert_eq!(resolve_model_name("openrouter/free", ""), FREE_ROUTER_MODEL);
        assert_eq!(resolve_model_name("some/model", ""), "some/model");
    }

    #[test]
    fn gate_blocks_paid_and_allows_upstream_free() {
        let mut gate = Gate::new(true, FREE_MODEL);
        let payload = json!({"model": "anthropic/claude-sonnet-4.5", "messages": [{"role": "user", "content": "hi"}]});
        let err = gate.resolve(&payload).unwrap_err();
        assert!(err.model_not_found);
        assert!(err.reason.contains("requires a Kilo account token"));

        gate.known_free = Some(Arc::new(|model: &str| model == "stealth/glyph-cluster"));
        assert!(gate.allows("stealth/glyph-cluster"));
        let ok = gate
            .resolve(&json!({"model": "stealth/glyph-cluster", "messages": [{"role": "user", "content": "hi"}]}))
            .unwrap();
        assert_eq!(ok, "stealth/glyph-cluster");
        assert!(!gate.allows("anthropic/claude-sonnet-4.5"));
    }

    #[test]
    fn gate_requires_messages() {
        let gate = Gate::new(true, FREE_MODEL);
        let err = gate
            .resolve(&json!({"model": "auto", "messages": []}))
            .unwrap_err();
        assert!(!err.model_not_found);
        assert_eq!(err.reason, "messages must be a non-empty array");
    }
}
