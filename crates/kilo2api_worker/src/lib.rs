#![cfg(target_arch = "wasm32")]

//! Cloudflare Worker 入口（workers-rs）：路由、鉴权、SSE 转发。

mod transport;

use std::cell::RefCell;

use futures_util::{StreamExt, stream};
use kilo2api_core::VERSION;
use kilo2api_core::config::{DEFAULT_MODEL, FREE_ONLY};
use kilo2api_core::error::{local_error, transport_error_body, upstream_error_body};
use kilo2api_core::gate::{FREE_MODEL, FREE_ROUTER_MODEL, is_free_id, resolve_model_name};
use kilo2api_core::model::ModelInfo;
use kilo2api_core::sse::{SseCollector, SseMirror, decorate_json};
use kilo2api_core::transport::ByteStream;
use kilo2api_core::{Config, Upstream, UpstreamError};
use serde_json::{Value, json};
use transport::WorkerTransport;
use worker::*;

const ENDPOINTS: [&str; 7] = [
    "/v1/chat/completions",
    "/chat/completions",
    "/v1/models",
    "/models",
    "/health",
    "/ip",
    "/",
];

const MAX_BODY_BYTES: usize = 32 << 20;

thread_local! {
    static FREE_IDS: RefCell<Vec<String>> = const { RefCell::new(Vec::new()) };
    static MODELS_FETCHED_AT: RefCell<f64> = const { RefCell::new(0.0) };
}

#[event(fetch)]
async fn main(req: Request, env: Env, _ctx: Context) -> Result<Response> {
    let url = req.url()?;
    let path = url.path().to_owned();
    let response = match (req.method(), path.as_str()) {
        (Method::Options, _) => preflight(),
        (Method::Get, "/" | "/health") => health(&env),
        (Method::Get, "/v1/models" | "/models") => models(&req, &env).await?,
        (Method::Post, "/v1/chat/completions" | "/chat/completions") => chat(req, &env).await?,
        (Method::Get, "/ip") => ip(&req),
        _ => json_response(local_error("Not found", "not_found"), 404),
    };
    Ok(with_cors(response))
}

fn preflight() -> Response {
    Response::empty().unwrap_or_else(|_| Response::error("", 204).unwrap())
}

fn health(env: &Env) -> Response {
    json_response(
        json!({
            "status": "ok",
            "version": VERSION,
            "endpoints": ENDPOINTS,
            "proxy": false,
            "runtime": "cloudflare-worker",
            "auth": env.var("API_KEY").map(|value| !value.to_string().is_empty()).unwrap_or(false),
        }),
        200,
    )
}

fn ip(req: &Request) -> Response {
    let mut payload = json!({"runtime": "cloudflare-worker"});
    if let Some(cf) = req.cf() {
        payload["cf"] = json!({
            "colo": cf.colo(),
            "country": cf.country(),
            "city": cf.city(),
            "region": cf.region(),
            "timezone": cf.timezone_name(),
        });
    }
    json_response(payload, 200)
}

async fn models(req: &Request, env: &Env) -> Result<Response> {
    if !authorized(req, env) {
        return Ok(json_response(
            local_error("Invalid API key", "invalid_api_key"),
            401,
        ));
    }
    let upstream = upstream();
    let transport = WorkerTransport::new();
    match refresh_models(&upstream, &transport).await {
        Ok(models) => {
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
            Ok(json_response(json!({"object": "list", "data": data}), 200))
        }
        Err(error) => Ok(json_response(transport_error_body(&error.to_string()), 502)),
    }
}

async fn chat(mut req: Request, env: &Env) -> Result<Response> {
    if !authorized(&req, env) {
        return Ok(json_response(
            local_error("Invalid API key", "invalid_api_key"),
            401,
        ));
    }
    let body = req.text().await?;
    if body.len() > MAX_BODY_BYTES {
        return Ok(json_response(
            local_error("request body too large", "payload_too_large"),
            413,
        ));
    }
    let payload: Value = match serde_json::from_str(&body) {
        Ok(payload) => payload,
        Err(_) => {
            return Ok(json_response(
                local_error("Invalid JSON body", "invalid_json"),
                400,
            ));
        }
    };

    let upstream = upstream();
    let transport = WorkerTransport::new();
    let model = match resolve_model(&payload, &upstream, &transport).await {
        Ok(model) => model,
        Err(response) => return Ok(response),
    };

    let stream = payload
        .get("stream")
        .and_then(Value::as_bool)
        .unwrap_or(false);
    match upstream.chat(&transport, &payload, &model).await {
        Ok(response) if stream => sse_response(response.body),
        Ok(response) => non_stream_response(response).await,
        Err(UpstreamError::Status { status, body, .. }) => {
            Ok(json_response(upstream_error_body(status, &body), status))
        }
        Err(error) => Ok(json_response(transport_error_body(&error.to_string()), 502)),
    }
}

async fn resolve_model(
    payload: &Value,
    upstream: &Upstream,
    transport: &WorkerTransport,
) -> std::result::Result<String, Response> {
    let raw = payload
        .get("model")
        .and_then(Value::as_str)
        .unwrap_or_default();
    let model = resolve_model_name(raw, DEFAULT_MODEL);
    let has_messages = payload
        .get("messages")
        .and_then(Value::as_array)
        .map(|messages| !messages.is_empty())
        .unwrap_or(false);
    if !has_messages {
        return Err(json_response(
            local_error("messages must be a non-empty array", "invalid_request"),
            400,
        ));
    }

    if is_free_id(&model) || is_known_free(&model) {
        return Ok(model);
    }
    // 免费但名字里没有 `:free` 后缀的模型，靠上游 isFree 标记放行。
    let _ = refresh_models(upstream, transport).await;
    if is_known_free(&model) {
        return Ok(model);
    }
    Err(json_response(
        local_error(
            &format!(
                "model {model:?} requires a Kilo account token (this proxy only serves the anonymous free tier: {FREE_MODEL}, {FREE_ROUTER_MODEL}, *:free and anything the gateway marks isFree)"
            ),
            "model_not_found",
        ),
        404,
    ))
}

fn is_known_free(model: &str) -> bool {
    FREE_IDS.with(|ids| ids.borrow().iter().any(|id| id == model))
}

async fn refresh_models(
    upstream: &Upstream,
    transport: &WorkerTransport,
) -> Result<Vec<ModelInfo>> {
    let now = Date::now().as_millis() as f64;
    let models = upstream
        .models(transport)
        .await
        .map_err(|error| worker::Error::RustError(error.to_string()))?;
    FREE_IDS.with(|ids| {
        let mut ids = ids.borrow_mut();
        ids.clear();
        ids.extend(
            models
                .iter()
                .filter(|model| model.free)
                .map(|model| model.id.clone()),
        );
    });
    MODELS_FETCHED_AT.with(|at| *at.borrow_mut() = now);
    Ok(models)
}

fn sse_response(body: ByteStream) -> Result<Response> {
    let mut response = Response::from_stream(mirror_stream(body))?;
    let headers = response.headers_mut();
    headers.set("content-type", "text/event-stream; charset=utf-8")?;
    headers.set("cache-control", "no-cache, no-transform")?;
    headers.set("x-accel-buffering", "no")?;
    Ok(response)
}

fn mirror_stream(
    body: ByteStream,
) -> impl futures_util::Stream<Item = Result<Vec<u8>, worker::Error>> {
    stream::unfold(
        (body, SseMirror::new(), false),
        |(mut body, mut mirror, done)| async move {
            if done {
                return None;
            }
            loop {
                match body.next().await {
                    Some(Ok(chunk)) => {
                        let out = mirror.push(&chunk);
                        if out.is_empty() {
                            continue;
                        }
                        return Some((Ok(out), (body, mirror, false)));
                    }
                    Some(Err(error)) => {
                        return Some((
                            Err(worker::Error::RustError(error.to_string())),
                            (body, mirror, true),
                        ));
                    }
                    None => {
                        let tail = mirror.finish();
                        if tail.is_empty() {
                            return None;
                        }
                        return Some((Ok(tail), (body, mirror, true)));
                    }
                }
            }
        },
    )
}

async fn non_stream_response(response: kilo2api_core::UpstreamResponse) -> Result<Response> {
    let is_sse = response
        .headers
        .get("content-type")
        .and_then(|value| value.to_str().ok())
        .map(|value| value.contains("text/event-stream"))
        .unwrap_or(false);
    let mut body = response.body;
    let mut buffer = Vec::new();
    while let Some(item) = body.next().await {
        match item {
            Ok(chunk) => {
                buffer.extend_from_slice(&chunk);
                if buffer.len() > MAX_BODY_BYTES {
                    break;
                }
            }
            Err(_) => break,
        }
    }
    if is_sse {
        let mut collector = SseCollector::new();
        collector.feed_text(&String::from_utf8_lossy(&buffer));
        return Ok(json_response(collector.into_value(), 200));
    }
    match decorate_json(&buffer)
        .map(|bytes| serde_json::from_slice::<Value>(&bytes))
        .unwrap_or(Err(serde_json::Error::io(std::io::Error::other(
            "invalid json",
        )))) {
        Ok(value) => Ok(json_response(value, 200)),
        Err(_) => Ok(json_response(
            transport_error_body("upstream returned invalid JSON"),
            502,
        )),
    }
}

fn upstream() -> Upstream {
    Upstream::new(&Config::default())
}

fn authorized(req: &Request, env: &Env) -> bool {
    let configured: Vec<String> = env
        .var("API_KEY")
        .map(|value| value.to_string())
        .unwrap_or_default()
        .split(',')
        .map(str::trim)
        .filter(|value| !value.is_empty())
        .map(str::to_owned)
        .collect();
    if configured.is_empty() {
        return true;
    }
    let token = req
        .headers()
        .get("authorization")
        .ok()
        .flatten()
        .or_else(|| req.headers().get("x-api-key").ok().flatten())
        .unwrap_or_default();
    let token = token.trim();
    let token = token
        .strip_prefix("Bearer ")
        .or_else(|| token.strip_prefix("bearer "))
        .unwrap_or(token)
        .trim();
    configured.iter().any(|key| key == token)
}

fn json_response(value: Value, status: u16) -> Response {
    let body = serde_json::to_string(&value).unwrap_or_else(|_| "{}".to_owned());
    let response = Response::ok(body).unwrap_or_else(|_| Response::error("", 500).unwrap());
    match status {
        200 => response,
        code => response.with_status(code),
    }
}

fn with_cors(mut response: Response) -> Response {
    let headers = response.headers_mut();
    headers.set("access-control-allow-origin", "*").ok();
    headers
        .set("access-control-allow-methods", "GET, POST, OPTIONS")
        .ok();
    headers
        .set(
            "access-control-allow-headers",
            "Authorization, X-API-Key, x-api-key, Content-Type",
        )
        .ok();
    response
}
