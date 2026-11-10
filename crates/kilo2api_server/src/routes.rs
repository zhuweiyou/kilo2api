//! HTTP 路由：只暴露 OpenAI 兼容面。

use std::sync::Arc;

use axum::body::Body;
use axum::extract::{Request, State};
use axum::http::header::{AUTHORIZATION, CONTENT_TYPE};
use axum::http::{HeaderMap, HeaderValue, Method, StatusCode};
use axum::middleware::{self, Next};
use axum::response::{IntoResponse, Response};
use axum::routing::{get, post};
use axum::{Json, Router};
use bytes::Bytes;
use futures_util::{StreamExt, stream};
use kilo2api_core::VERSION;
use kilo2api_core::config::FREE_ONLY;
use kilo2api_core::error::{local_error, transport_error_body, upstream_error_body};
use kilo2api_core::sse::{SseCollector, SseMirror, decorate_json};
use kilo2api_core::transport::{ByteStream, UpstreamResponse};
use kilo2api_core::{GateError, UpstreamError};
use serde_json::{Value, json};

use crate::AppState;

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

pub fn router(state: Arc<AppState>) -> Router {
    Router::new()
        .route("/", get(health))
        .route("/health", get(health))
        .route("/ip", get(ip))
        .route("/v1/models", get(models))
        .route("/models", get(models))
        .route("/v1/chat/completions", post(chat))
        .route("/chat/completions", post(chat))
        .layer(middleware::from_fn(cors))
        .with_state(state)
}

async fn cors(request: Request, next: Next) -> Response {
    if request.method() == Method::OPTIONS {
        let mut response = StatusCode::NO_CONTENT.into_response();
        apply_cors(response.headers_mut());
        return response;
    }
    let mut response = next.run(request).await;
    apply_cors(response.headers_mut());
    response
}

fn apply_cors(headers: &mut HeaderMap) {
    headers.insert("access-control-allow-origin", HeaderValue::from_static("*"));
    headers.insert(
        "access-control-allow-methods",
        HeaderValue::from_static("GET, POST, OPTIONS"),
    );
    headers.insert(
        "access-control-allow-headers",
        HeaderValue::from_static("Authorization, X-API-Key, x-api-key, Content-Type"),
    );
}

async fn health(State(state): State<Arc<AppState>>) -> Response {
    (
        StatusCode::OK,
        Json(json!({
            "status": "ok",
            "version": VERSION,
            "endpoints": ENDPOINTS,
            "proxy": state.cfg.proxy_url.is_some(),
        })),
    )
        .into_response()
}

async fn ip(State(state): State<Arc<AppState>>) -> Response {
    match state.transport.outbound_ip().await {
        Ok(ip) => (StatusCode::OK, Json(json!({ "ip": ip }))).into_response(),
        Err(error) => (StatusCode::BAD_GATEWAY, Json(transport_error_body(&error))).into_response(),
    }
}

async fn models(State(state): State<Arc<AppState>>, headers: HeaderMap) -> Response {
    if !authorized(&state, &headers) {
        return unauthorized();
    }
    match state
        .catalog
        .models(&state.upstream, &*state.transport)
        .await
    {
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
            (
                StatusCode::OK,
                Json(json!({"object": "list", "data": data})),
            )
                .into_response()
        }
        Err(error) => (StatusCode::BAD_GATEWAY, Json(transport_error_body(&error))).into_response(),
    }
}

async fn chat(State(state): State<Arc<AppState>>, headers: HeaderMap, body: Bytes) -> Response {
    if !authorized(&state, &headers) {
        return unauthorized();
    }
    if body.len() > MAX_BODY_BYTES {
        return error_json(
            StatusCode::PAYLOAD_TOO_LARGE,
            local_error("request body too large", "payload_too_large"),
        );
    }
    let payload: Value = match serde_json::from_slice(&body) {
        Ok(payload) => payload,
        Err(_) => {
            return error_json(
                StatusCode::BAD_REQUEST,
                local_error("Invalid JSON body", "invalid_json"),
            );
        }
    };

    let model = match resolve_model(&state, &payload).await {
        Ok(model) => model,
        Err(error) => return gate_error_response(&error),
    };

    let stream = payload
        .get("stream")
        .and_then(Value::as_bool)
        .unwrap_or(false);
    match state
        .upstream
        .chat(&*state.transport, &payload, &model)
        .await
    {
        Ok(response) if stream => sse_response(response.body),
        Ok(response) => non_stream_response(response).await,
        Err(UpstreamError::Status {
            status,
            body,
            retry_after,
        }) => error_json_with_retry(status, upstream_error_body(status, &body), retry_after),
        Err(error) => error_json(
            StatusCode::BAD_GATEWAY,
            transport_error_body(&error.to_string()),
        ),
    }
}

async fn resolve_model(state: &AppState, payload: &Value) -> Result<String, GateError> {
    match state.gate.resolve(payload) {
        Ok(model) => Ok(model),
        Err(error) if error.model_not_found => {
            state.refresh_catalog().await;
            state.gate.resolve(payload)
        }
        Err(error) => Err(error),
    }
}

fn gate_error_response(error: &GateError) -> Response {
    let status = if error.model_not_found {
        StatusCode::NOT_FOUND
    } else {
        StatusCode::BAD_REQUEST
    };
    let code = if error.model_not_found {
        "model_not_found"
    } else {
        "invalid_request"
    };
    error_json(status, local_error(&error.reason, code))
}

fn sse_response(body: ByteStream) -> Response {
    Response::builder()
        .status(StatusCode::OK)
        .header(CONTENT_TYPE, "text/event-stream; charset=utf-8")
        .header("cache-control", "no-cache, no-transform")
        .header("x-accel-buffering", "no")
        .body(Body::from_stream(mirror_stream(body)))
        .unwrap_or_else(|_| StatusCode::INTERNAL_SERVER_ERROR.into_response())
}

fn mirror_stream(
    body: ByteStream,
) -> impl futures_util::Stream<Item = Result<Bytes, std::io::Error>> + Send {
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
                        return Some((Ok(Bytes::from(out)), (body, mirror, false)));
                    }
                    Some(Err(error)) => {
                        return Some((
                            Err(std::io::Error::other(error.to_string())),
                            (body, mirror, true),
                        ));
                    }
                    None => {
                        let tail = mirror.finish();
                        if tail.is_empty() {
                            return None;
                        }
                        return Some((Ok(Bytes::from(tail)), (body, mirror, true)));
                    }
                }
            }
        },
    )
}

async fn non_stream_response(response: UpstreamResponse) -> Response {
    let is_sse = response
        .headers
        .get(CONTENT_TYPE)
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
        return (StatusCode::OK, Json(collector.into_value())).into_response();
    }
    let decorated = match decorate_json(&buffer) {
        Ok(decorated) => decorated,
        Err(_) => {
            return error_json(
                StatusCode::BAD_GATEWAY,
                transport_error_body("upstream returned invalid JSON"),
            );
        }
    };
    match serde_json::from_slice::<Value>(&decorated) {
        Ok(value) => (StatusCode::OK, Json(value)).into_response(),
        Err(_) => error_json(
            StatusCode::BAD_GATEWAY,
            transport_error_body("upstream returned invalid JSON"),
        ),
    }
}

fn authorized(state: &AppState, headers: &HeaderMap) -> bool {
    state.cfg.authorized(&bearer(headers))
}

fn bearer(headers: &HeaderMap) -> String {
    let raw = headers
        .get(AUTHORIZATION)
        .or_else(|| headers.get("x-api-key"))
        .and_then(|value| value.to_str().ok())
        .unwrap_or_default()
        .trim();
    match raw.get(..7) {
        Some(prefix) if prefix.eq_ignore_ascii_case("bearer ") => raw[7..].trim().to_owned(),
        _ => raw.to_owned(),
    }
}

fn unauthorized() -> Response {
    error_json(
        StatusCode::UNAUTHORIZED,
        local_error("Invalid API key", "invalid_api_key"),
    )
}

fn error_json(status: StatusCode, value: Value) -> Response {
    (status, Json(value)).into_response()
}

fn error_json_with_retry(status: u16, value: Value, retry_after: Option<String>) -> Response {
    let mut response = error_json(
        StatusCode::from_u16(status).unwrap_or(StatusCode::BAD_GATEWAY),
        value,
    );
    if let Some(value) = retry_after {
        if let Ok(header) = HeaderValue::from_str(&value) {
            response.headers_mut().insert("retry-after", header);
        }
    }
    response
}
