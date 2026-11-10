//! napi-rs 导出：Vercel 的 Node 函数直接 `require` 这个 addon，
//! 不用 spawn 子进程，也不用 stdio JSON-RPC。

mod transport;

use std::collections::HashSet;
use std::sync::{Arc, Mutex, RwLock};
use std::time::Instant;

use futures_util::StreamExt;
use kilo2api_core::VERSION;
use kilo2api_core::config::{DEFAULT_MODEL, FREE_ONLY, MODEL_CACHE_TTL};
use kilo2api_core::error::{local_error, transport_error_body, upstream_error_body};
use kilo2api_core::sse::SseMirror;
use kilo2api_core::{Config, Gate, GateError, ModelInfo, Upstream, UpstreamError};
use napi::Status;
use napi::bindgen_prelude::Unknown;
use napi::bindgen_prelude::*;
use napi::threadsafe_function::{ThreadsafeFunction, ThreadsafeFunctionCallMode};
use napi_derive::napi;
use serde_json::{Value, json};

/// `configure()` 的可选参数；`baseUrl` 供测试与自建镜像使用。
#[napi(object)]
pub struct ConfigureOptions {
    pub api_key: Option<String>,
    pub debug: Option<bool>,
    pub proxy_url: Option<String>,
    pub base_url: Option<String>,
}

/// 流式调用的结果。`status != 200` 时 `body` 是 OpenAI 风格错误 JSON。
#[napi(object)]
pub struct StreamResult {
    pub status: u32,
    pub bytes: u32,
    pub body: Option<String>,
}

struct NodeState {
    cfg: Config,
    upstream: Upstream,
    transport: transport::ReqwestTransport,
    gate: Gate,
    free_ids: Arc<RwLock<HashSet<String>>>,
    catalog: Mutex<Option<(Vec<ModelInfo>, Instant)>>,
}

static STATE: Mutex<Option<Arc<NodeState>>> = Mutex::new(None);

fn build_state(cfg: Config, base_url: Option<String>) -> Result<Arc<NodeState>> {
    let transport = transport::ReqwestTransport::new(cfg.proxy_url.as_deref())
        .map_err(|error| Error::new(Status::GenericFailure, error))?;
    let mut upstream = Upstream::new(&cfg);
    if let Some(base_url) = base_url {
        upstream = upstream.with_base_url(base_url);
    }
    let free_ids = Arc::new(RwLock::new(HashSet::new()));
    let mut gate = Gate::new(FREE_ONLY, DEFAULT_MODEL);
    let free_ids_for_gate = Arc::clone(&free_ids);
    gate.known_free = Some(Arc::new(move |model: &str| {
        free_ids_for_gate
            .read()
            .map(|set| set.contains(model))
            .unwrap_or(false)
    }));
    Ok(Arc::new(NodeState {
        cfg,
        upstream,
        transport,
        gate,
        free_ids,
        catalog: Mutex::new(None),
    }))
}

fn state() -> Result<Arc<NodeState>> {
    if let Some(state) = STATE.lock().map_err(lock_error)?.clone() {
        return Ok(state);
    }
    let cfg = Config::from_env()
        .map_err(|error| Error::new(Status::GenericFailure, error.to_string()))?;
    let state = build_state(cfg, None)?;
    *STATE.lock().map_err(lock_error)? = Some(Arc::clone(&state));
    Ok(state)
}

fn lock_error<T>(error: std::sync::PoisonError<T>) -> Error {
    Error::new(Status::GenericFailure, error.to_string())
}

impl NodeState {
    async fn models(&self) -> Result<Vec<ModelInfo>> {
        if let Some((models, fetched_at)) = self
            .catalog
            .lock()
            .map_err(lock_error)?
            .as_ref()
            .map(|(models, at)| (models.clone(), *at))
        {
            if fetched_at.elapsed() < MODEL_CACHE_TTL {
                return Ok(models);
            }
        }
        match self.upstream.models(&self.transport).await {
            Ok(models) => {
                if let Ok(mut free) = self.free_ids.write() {
                    *free = models
                        .iter()
                        .filter(|model| model.free)
                        .map(|model| model.id.clone())
                        .collect();
                }
                *self.catalog.lock().map_err(lock_error)? = Some((models.clone(), Instant::now()));
                Ok(models)
            }
            Err(error) => match self.catalog.lock().map_err(lock_error)?.as_ref() {
                Some((models, _)) => Ok(models.clone()),
                None => Err(Error::new(Status::GenericFailure, error.to_string())),
            },
        }
    }

    async fn refresh_catalog(&self) {
        let _ = self.models().await;
    }
}

fn map_gate_error(error: &GateError) -> StreamResult {
    let (status, code) = if error.model_not_found {
        (404, "model_not_found")
    } else {
        (400, "invalid_request")
    };
    StreamResult {
        status,
        bytes: 0,
        body: Some(
            serde_json::to_string(&local_error(&error.reason, code))
                .unwrap_or_else(|_| "{}".into()),
        ),
    }
}

fn map_upstream_error(error: UpstreamError) -> StreamResult {
    match error {
        UpstreamError::Status { status, body, .. } => StreamResult {
            status: status as u32,
            bytes: 0,
            body: Some(
                serde_json::to_string(&upstream_error_body(status, &body))
                    .unwrap_or_else(|_| "{}".into()),
            ),
        },
        other => StreamResult {
            status: 502,
            bytes: 0,
            body: Some(
                serde_json::to_string(&transport_error_body(&other.to_string()))
                    .unwrap_or_else(|_| "{}".into()),
            ),
        },
    }
}

async fn resolve_model(
    state: &NodeState,
    payload: &Value,
) -> Result<std::result::Result<String, StreamResult>> {
    match state.gate.resolve(payload) {
        Ok(model) => Ok(Ok(model)),
        Err(error) if error.model_not_found => {
            state.refresh_catalog().await;
            match state.gate.resolve(payload) {
                Ok(model) => Ok(Ok(model)),
                Err(error) => Ok(Err(map_gate_error(&error))),
            }
        }
        Err(error) => Ok(Err(map_gate_error(&error))),
    }
}

/// 覆盖环境变量形态的配置；不调用时按 `PORT/API_KEY/DEBUG/PROXY_URL` 初始化。
#[napi]
pub fn configure(options: Option<ConfigureOptions>) -> Result<()> {
    let options = options.unwrap_or(ConfigureOptions {
        api_key: None,
        debug: None,
        proxy_url: None,
        base_url: None,
    });
    let mut cfg = Config::from_env()
        .map_err(|error| Error::new(Status::GenericFailure, error.to_string()))?;
    if let Some(api_key) = options.api_key {
        cfg.api_keys = api_key
            .split(',')
            .map(str::trim)
            .filter(|value| !value.is_empty())
            .map(str::to_owned)
            .collect();
    }
    if let Some(debug) = options.debug {
        cfg.debug = debug;
    }
    if let Some(proxy_url) = options.proxy_url {
        cfg.proxy_url = (!proxy_url.trim().is_empty()).then(|| proxy_url.trim().to_owned());
    }
    let state = build_state(cfg, options.base_url)?;
    *STATE.lock().map_err(lock_error)? = Some(state);
    Ok(())
}

/// 流式对话：每批 SSE 字节通过 `on_chunk` 推给 JS。
#[napi]
pub async fn chat_stream(
    body: String,
    on_chunk: ThreadsafeFunction<String, Unknown<'static>, String, Status, false>,
) -> Result<StreamResult> {
    let state = state()?;
    let payload: Value = serde_json::from_str(&body)
        .map_err(|error| Error::new(Status::InvalidArg, format!("invalid json: {error}")))?;
    let model = match resolve_model(&state, &payload).await? {
        Ok(model) => model,
        Err(result) => return Ok(result),
    };
    let response = match state
        .upstream
        .chat(&state.transport, &payload, &model)
        .await
    {
        Ok(response) => response,
        Err(error) => return Ok(map_upstream_error(error)),
    };

    let mut body = response.body;
    let mut mirror = SseMirror::new();
    let mut bytes = 0usize;
    while let Some(item) = body.next().await {
        match item {
            Ok(chunk) => {
                let out = mirror.push(&chunk);
                if out.is_empty() {
                    continue;
                }
                bytes += out.len();
                let _ = on_chunk.call(
                    String::from_utf8_lossy(&out).into_owned(),
                    ThreadsafeFunctionCallMode::NonBlocking,
                );
            }
            Err(error) => {
                return Ok(StreamResult {
                    status: 502,
                    bytes: bytes as u32,
                    body: Some(
                        serde_json::to_string(&transport_error_body(&error.to_string()))
                            .unwrap_or_else(|_| "{}".into()),
                    ),
                });
            }
        }
    }
    let tail = mirror.finish();
    if !tail.is_empty() {
        bytes += tail.len();
        let _ = on_chunk.call(
            String::from_utf8_lossy(&tail).into_owned(),
            ThreadsafeFunctionCallMode::NonBlocking,
        );
    }
    Ok(StreamResult {
        status: 200,
        bytes: bytes as u32,
        body: None,
    })
}

/// 非流式对话结果。
#[napi(object)]
pub struct ChatResult {
    pub status: u32,
    pub body: String,
}

/// 非流式对话：返回状态码与完整 JSON 文本。
#[napi]
pub async fn chat(body: String) -> Result<ChatResult> {
    let state = state()?;
    let payload: Value = serde_json::from_str(&body)
        .map_err(|error| Error::new(Status::InvalidArg, format!("invalid json: {error}")))?;
    let model = match resolve_model(&state, &payload).await? {
        Ok(model) => model,
        Err(result) => {
            return Ok(ChatResult {
                status: result.status,
                body: result.body.unwrap_or_else(|| "{}".into()),
            });
        }
    };
    let response = match state
        .upstream
        .chat(&state.transport, &payload, &model)
        .await
    {
        Ok(response) => response,
        Err(error) => {
            let mapped = map_upstream_error(error);
            return Ok(ChatResult {
                status: mapped.status,
                body: mapped.body.unwrap_or_else(|| "{}".into()),
            });
        }
    };
    let mut body = response.body;
    let mut buffer = Vec::new();
    while let Some(item) = body.next().await {
        let Ok(chunk) = item else { break };
        buffer.extend_from_slice(&chunk);
        if buffer.len() > 32 << 20 {
            break;
        }
    }
    let is_sse = response
        .headers
        .get("content-type")
        .and_then(|value| value.to_str().ok())
        .map(|value| value.contains("text/event-stream"))
        .unwrap_or(false);
    if is_sse {
        let mut collector = kilo2api_core::sse::SseCollector::new();
        collector.feed_text(&String::from_utf8_lossy(&buffer));
        let value = collector.into_value();
        return Ok(ChatResult {
            status: 200,
            body: serde_json::to_string(&value).unwrap_or_else(|_| "{}".into()),
        });
    }
    let decorated = kilo2api_core::sse::decorate_json(&buffer).unwrap_or_else(|_| buffer.clone());
    Ok(ChatResult {
        status: 200,
        body: String::from_utf8_lossy(&decorated).into_owned(),
    })
}

/// 模型列表（免费过滤后）的 JSON 文本。
#[napi]
pub async fn models() -> Result<String> {
    let state = state()?;
    let models = state.models().await?;
    let data: Vec<Value> = models
        .iter()
        .filter(|model| !FREE_ONLY || model.free)
        .map(|model| {
            let mut item = json!({
                "id": model.id,
                "object": "model",
                "created": model.created,
                "owned_by": "kilo",
            });
            if let Some(name) = &model.name {
                item["name"] = Value::String(name.clone());
            }
            item
        })
        .collect();
    Ok(
        serde_json::to_string(&json!({"object": "list", "data": data}))
            .unwrap_or_else(|_| "{}".into()),
    )
}

/// 状态 JSON 文本。
#[napi]
pub fn health() -> String {
    let proxy = STATE
        .lock()
        .ok()
        .and_then(|state| state.as_ref().map(|state| state.cfg.proxy_url.is_some()))
        .unwrap_or(false);
    serde_json::to_string(&json!({
        "status": "ok",
        "version": VERSION,
        "endpoints": [
            "/v1/chat/completions", "/chat/completions",
            "/v1/models", "/models",
            "/health"
        ],
        "proxy": proxy,
    }))
    .unwrap_or_else(|_| "{}".into())
}
