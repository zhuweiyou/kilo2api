//! 上游编排：拼请求头、发请求、429/5xx 重试、读错误体。
//! 具体怎么发由 `HttpTransport` 决定（reqwest / worker::Fetch）。

use std::time::Duration;

use bytes::Bytes;
use futures_util::StreamExt;
use http::{HeaderMap, Method};
use serde_json::Value;

use crate::config::{self, Config};
use crate::model::{ModelInfo, parse_models};
use crate::retry::{backoff, retry_after, retryable};
use crate::shape;
use crate::transport::{ByteStream, HttpTransport, UpstreamRequest, UpstreamResponse};
use crate::util;

#[derive(Debug)]
pub enum UpstreamError {
    /// 上游非 200；保留状态码、正文与 `Retry-After`。
    Status {
        status: u16,
        body: Vec<u8>,
        retry_after: Option<String>,
    },
    Transport(String),
    Shape(String),
}

impl std::fmt::Display for UpstreamError {
    fn fmt(&self, formatter: &mut std::fmt::Formatter<'_>) -> std::fmt::Result {
        match self {
            Self::Status { status, body, .. } => write!(
                formatter,
                "upstream HTTP {status}: {}",
                String::from_utf8_lossy(body).trim()
            ),
            Self::Transport(message) => write!(formatter, "transport: {message}"),
            Self::Shape(message) => write!(formatter, "shape: {message}"),
        }
    }
}

impl std::error::Error for UpstreamError {}

/// 上游客户端元数据（地址、匿名牌、复刻的头）。
pub struct Upstream {
    pub base_url: String,
    token: String,
    user_agent: String,
    editor_name: String,
    machine_id: String,
}

impl Upstream {
    pub fn new(_cfg: &Config) -> Self {
        Self {
            base_url: config::DEFAULT_GATEWAY_BASE_URL.to_owned(),
            token: config::ANONYMOUS_TOKEN.to_owned(),
            user_agent: config::DEFAULT_USER_AGENT.to_owned(),
            editor_name: config::DEFAULT_EDITOR_NAME.to_owned(),
            machine_id: util::machine_id().to_owned(),
        }
    }

    pub fn with_base_url(mut self, base_url: impl Into<String>) -> Self {
        self.base_url = base_url.into();
        self
    }

    fn base_headers(&self) -> Vec<(String, String)> {
        vec![
            ("authorization".to_owned(), format!("Bearer {}", self.token)),
            ("content-type".to_owned(), "application/json".to_owned()),
            ("accept".to_owned(), "application/json".to_owned()),
            ("user-agent".to_owned(), self.user_agent.clone()),
            ("http-referer".to_owned(), "https://kilo.ai/".to_owned()),
            ("x-title".to_owned(), "Kilo Code".to_owned()),
            ("x-kilocode-editorname".to_owned(), self.editor_name.clone()),
            ("x-kilocode-machineid".to_owned(), self.machine_id.clone()),
            ("x-kilocode-taskid".to_owned(), util::uuid_v4()),
            ("x-kilocode-projectid".to_owned(), util::random_hex(20)),
        ]
    }

    pub fn chat_request(&self, body: Vec<u8>) -> UpstreamRequest {
        UpstreamRequest {
            method: Method::POST,
            url: format!("{}{}", self.base_url, config::CHAT_PATH),
            headers: self.base_headers(),
            body: Some(Bytes::from(body)),
        }
    }

    pub fn models_request(&self) -> UpstreamRequest {
        UpstreamRequest {
            method: Method::GET,
            url: format!("{}{}", self.base_url, config::MODELS_PATH),
            headers: self.base_headers(),
            body: None,
        }
    }

    /// 整形 + 重试后返回 200 的上游响应（流式正文由调用方接管）。
    pub async fn chat<T: HttpTransport>(
        &self,
        transport: &T,
        payload: &Value,
        model: &str,
    ) -> Result<UpstreamResponse, UpstreamError> {
        let body = shape::build(payload, model)
            .map_err(|error| UpstreamError::Shape(error.to_string()))?;
        self.send_chat(transport, body).await
    }

    async fn send_chat<T: HttpTransport>(
        &self,
        transport: &T,
        body: Vec<u8>,
    ) -> Result<UpstreamResponse, UpstreamError> {
        let mut last: Option<(u16, Vec<u8>, Option<String>)> = None;
        for attempt in 0..config::MAX_ATTEMPTS {
            match transport.send(self.chat_request(body.clone())).await {
                Ok(response) if response.status == 200 => return Ok(response),
                Ok(response) => {
                    let status = response.status;
                    let retry_header = header_string(&response.headers, "retry-after");
                    let text = read_limited(response.body, 64 * 1024).await;
                    let can_retry = attempt + 1 < config::MAX_ATTEMPTS && retryable(status);
                    last = Some((status, text, retry_header.clone()));
                    if !can_retry {
                        break;
                    }
                    let wait =
                        retry_after(retry_header.as_deref()).unwrap_or_else(|| backoff(attempt));
                    sleep(wait).await;
                }
                Err(error) => {
                    if attempt + 1 == config::MAX_ATTEMPTS {
                        return Err(UpstreamError::Transport(error.to_string()));
                    }
                    sleep(backoff(attempt)).await;
                }
            }
        }
        match last {
            Some((status, body, retry_after)) => Err(UpstreamError::Status {
                status,
                body,
                retry_after,
            }),
            None => Err(UpstreamError::Transport(
                "upstream request failed".to_owned(),
            )),
        }
    }

    /// 拉取模型列表并解析成 `ModelInfo`。
    pub async fn models<T: HttpTransport>(
        &self,
        transport: &T,
    ) -> Result<Vec<ModelInfo>, UpstreamError> {
        let response = transport
            .send(self.models_request())
            .await
            .map_err(|error| UpstreamError::Transport(error.to_string()))?;
        if response.status != 200 {
            let body = read_limited(response.body, 64 * 1024).await;
            return Err(UpstreamError::Status {
                status: response.status,
                body,
                retry_after: None,
            });
        }
        let bytes = read_limited(response.body, 32 * 1024 * 1024).await;
        parse_models(&bytes).map_err(|error| UpstreamError::Shape(error.to_string()))
    }
}

fn header_string(headers: &HeaderMap, name: &str) -> Option<String> {
    headers
        .get(name)
        .and_then(|value| value.to_str().ok())
        .map(str::to_owned)
}

async fn read_limited(mut body: ByteStream, limit: usize) -> Vec<u8> {
    let mut out = Vec::new();
    while let Some(item) = body.next().await {
        let Ok(chunk) = item else { break };
        let remaining = limit.saturating_sub(out.len());
        if remaining == 0 {
            break;
        }
        out.extend_from_slice(&chunk[..chunk.len().min(remaining)]);
    }
    out
}

async fn sleep(duration: Duration) {
    #[cfg(not(target_arch = "wasm32"))]
    tokio::time::sleep(duration).await;
    #[cfg(target_arch = "wasm32")]
    {
        // Workers 里没有 tokio；重试间隔退化为立即重试（次数仍是 MAX_ATTEMPTS）。
        let _ = duration;
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn chat_request_reproduces_client_headers() {
        let upstream = Upstream::new(&Config::default());
        let request = upstream.chat_request(b"{}".to_vec());
        assert_eq!(request.method, Method::POST);
        assert!(request.url.ends_with("/chat/completions"));
        let headers: std::collections::HashMap<_, _> = request.headers.into_iter().collect();
        assert_eq!(headers["authorization"], "Bearer anonymous");
        assert_eq!(headers["http-referer"], "https://kilo.ai/");
        assert_eq!(headers["x-title"], "Kilo Code");
        assert_eq!(headers["user-agent"], config::DEFAULT_USER_AGENT);
        assert!(headers.contains_key("x-kilocode-taskid"));
        assert!(headers.contains_key("x-kilocode-projectid"));
    }

    #[test]
    fn models_request_is_a_get() {
        let upstream = Upstream::new(&Config::default());
        let request = upstream.models_request();
        assert_eq!(request.method, Method::GET);
        assert!(request.url.ends_with("/models"));
        assert!(request.body.is_none());
    }
}
