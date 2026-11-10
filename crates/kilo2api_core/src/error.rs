//! 上游/本地错误 → OpenAI 风格错误体。

use serde_json::{Value, json};

/// 解析上游错误正文里的 message / code。
fn parse_upstream(body: &[u8]) -> (Option<String>, Option<String>) {
    let Ok(value) = serde_json::from_slice::<Value>(body) else {
        let text = String::from_utf8_lossy(body).trim().to_owned();
        return (if text.is_empty() { None } else { Some(text) }, None);
    };
    let message = value
        .pointer("/error/message")
        .and_then(Value::as_str)
        .or_else(|| value.get("message").and_then(Value::as_str))
        .map(str::to_owned);
    let code = value
        .pointer("/error/code")
        .and_then(|code| match code {
            Value::String(text) => Some(text.clone()),
            Value::Number(number) => Some(number.to_string()),
            _ => None,
        })
        .or_else(|| {
            value
                .pointer("/error/type")
                .and_then(Value::as_str)
                .map(str::to_owned)
        })
        .or_else(|| {
            value
                .get("error_type")
                .and_then(Value::as_str)
                .map(str::to_owned)
        });
    (message, code)
}

fn normalize_code(status: u16, upstream: Option<String>) -> String {
    let code = upstream.unwrap_or_default().to_ascii_lowercase();
    match code.as_str() {
        "paid_model_auth_required" | "authentication_required" | "invalid_token" => {
            "upstream_auth_error".to_owned()
        }
        "" => match status {
            429 => "rate_limit_exceeded".to_owned(),
            401..=403 => "upstream_auth_error".to_owned(),
            404 => "model_not_found".to_owned(),
            400..=499 => "upstream_invalid_request".to_owned(),
            _ => "upstream_error".to_owned(),
        },
        other => other.to_owned(),
    }
}

/// 上游非 2xx → OpenAI 错误体。
pub fn upstream_error_body(status: u16, body: &[u8]) -> Value {
    let (message, code) = parse_upstream(body);
    let message = message.unwrap_or_else(|| {
        let reason = http::StatusCode::from_u16(status)
            .ok()
            .and_then(|status| status.canonical_reason())
            .unwrap_or("Upstream error");
        format!("Upstream returned {status} {reason}")
    });
    let kind = match status {
        429 => "rate_limit_error",
        401..=403 => "authentication_error",
        400..=499 => "invalid_request_error",
        _ => "upstream_error",
    };
    json!({
        "error": {
            "message": message,
            "type": kind,
            "code": normalize_code(status, code),
        }
    })
}

/// 本地校验错误体。
pub fn local_error(message: &str, code: &str) -> Value {
    json!({
        "error": {
            "message": message,
            "type": "invalid_request_error",
            "code": code,
        }
    })
}

/// 传输层失败（连不上、超时等）→ 502 语义的错误体。
pub fn transport_error_body(message: &str) -> Value {
    json!({
        "error": {
            "message": format!("Upstream error: {message}"),
            "type": "upstream_error",
            "code": "upstream_error",
        }
    })
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn maps_paid_model_auth() {
        let body = br#"{"error":{"code":"PAID_MODEL_AUTH_REQUIRED","message":"You need to sign in to use this model."},"error_type":"paid_model_auth_required"}"#;
        let value = upstream_error_body(401, body);
        assert_eq!(
            value["error"]["message"],
            "You need to sign in to use this model."
        );
        assert_eq!(value["error"]["type"], "authentication_error");
        assert_eq!(value["error"]["code"], "upstream_auth_error");
    }

    #[test]
    fn maps_rate_limit() {
        let value = upstream_error_body(429, br#"{"error":{"message":"slow down"}}"#);
        assert_eq!(value["error"]["type"], "rate_limit_error");
        assert_eq!(value["error"]["code"], "rate_limit_exceeded");
    }

    #[test]
    fn falls_back_to_plain_text() {
        let value = upstream_error_body(500, b"boom");
        assert_eq!(value["error"]["message"], "boom");
        assert_eq!(value["error"]["type"], "upstream_error");
        assert_eq!(value["error"]["code"], "upstream_error");
    }

    #[test]
    fn builds_local_errors() {
        let value = local_error("model not found", "model_not_found");
        assert_eq!(value["error"]["code"], "model_not_found");
    }
}
