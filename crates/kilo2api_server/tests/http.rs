//! server 集成测试：httptest 风格的假上游 + 本地代理，全程走真实 HTTP。

use std::sync::atomic::{AtomicUsize, Ordering};
use std::sync::{Arc, Mutex};

use axum::body::{Body, Bytes};
use axum::extract::State;
use axum::http::{HeaderMap, StatusCode};
use axum::response::{IntoResponse, Response};
use axum::routing::{get, post};
use axum::{Json, Router};
use kilo2api_core::{Config, Upstream};
use kilo2api_server::{AppState, app};
use serde_json::{Value, json};

const SSE_BODY: &str = "data: {\"id\":\"gen-1\",\"object\":\"chat.completion.chunk\",\"model\":\"stealth/glyph-cluster\",\"choices\":[{\"index\":0,\"delta\":{\"content\":\"\",\"reasoning\":\"hmm\"},\"finish_reason\":null}]}\n\n\
                         data: {\"id\":\"gen-1\",\"object\":\"chat.completion.chunk\",\"model\":\"stealth/glyph-cluster\",\"choices\":[{\"index\":0,\"delta\":{\"content\":\"pong\"},\"finish_reason\":\"stop\"}],\"usage\":{\"total_tokens\":5}}\n\n\
                         data: [DONE]\n\n";

const JSON_BODY: &str = r#"{"id":"gen-2","object":"chat.completion","created":1,"model":"nvidia/nemotron-3-ultra-550b-a55b:free","choices":[{"index":0,"message":{"role":"assistant","content":"pong","reasoning":"because"},"finish_reason":"stop"}],"usage":{"total_tokens":5}}"#;

#[derive(Clone, Copy, PartialEq)]
enum Mode {
    Json,
    Sse,
    RateLimitOnce,
}

#[derive(Clone)]
struct Stub {
    mode: Arc<Mutex<Mode>>,
    calls: Arc<AtomicUsize>,
    last_body: Arc<Mutex<Option<Value>>>,
    last_headers: Arc<Mutex<Option<HeaderMap>>>,
}

impl Default for Stub {
    fn default() -> Self {
        Self {
            mode: Arc::new(Mutex::new(Mode::Json)),
            calls: Arc::new(AtomicUsize::new(0)),
            last_body: Arc::new(Mutex::new(None)),
            last_headers: Arc::new(Mutex::new(None)),
        }
    }
}

async fn spawn(app: Router) -> String {
    let listener = tokio::net::TcpListener::bind("127.0.0.1:0").await.unwrap();
    let addr = listener.local_addr().unwrap();
    tokio::spawn(async move {
        axum::serve(listener, app).await.unwrap();
    });
    format!("http://{addr}")
}

async fn stub_chat(State(stub): State<Stub>, headers: HeaderMap, body: Bytes) -> Response {
    let call = stub.calls.fetch_add(1, Ordering::SeqCst) + 1;
    if let Ok(mut slot) = stub.last_body.lock() {
        *slot = serde_json::from_slice(&body).ok();
    }
    if let Ok(mut slot) = stub.last_headers.lock() {
        *slot = Some(headers);
    }
    let mode = *stub.mode.lock().unwrap();
    if mode == Mode::RateLimitOnce && call == 1 {
        return (
            StatusCode::TOO_MANY_REQUESTS,
            Json(json!({"error": {"message": "slow down"}})),
        )
            .into_response();
    }
    if mode == Mode::Sse {
        return Response::builder()
            .status(StatusCode::OK)
            .header("content-type", "text/event-stream")
            .body(Body::from(SSE_BODY))
            .unwrap();
    }
    Response::builder()
        .status(StatusCode::OK)
        .header("content-type", "application/json")
        .body(Body::from(JSON_BODY))
        .unwrap()
}

async fn stub_models() -> Json<Value> {
    Json(json!({"data": [
        {"id": "kilo-auto/free", "name": "Auto Free", "created": 1, "isFree": true},
        {"id": "stealth/glyph-cluster", "isFree": true},
        {"id": "anthropic/claude-sonnet-4.5", "isFree": false, "pricing": {"prompt": "0.000003", "completion": "0.000015"}}
    ]}))
}

struct Harness {
    proxy: String,
    stub: Stub,
}

async fn harness(mode: Mode, api_key: Option<&str>) -> Harness {
    let stub = Stub::default();
    *stub.mode.lock().unwrap() = mode;
    let upstream = Router::new()
        .route("/chat/completions", post(stub_chat))
        .route("/models", get(stub_models))
        .with_state(stub.clone());
    let upstream_base = spawn(upstream).await;

    let cfg = Config {
        api_keys: api_key.map(|key| vec![key.to_owned()]).unwrap_or_default(),
        ..Config::default()
    };
    let state = AppState::new(cfg)
        .unwrap()
        .with_upstream(Upstream::new(&Config::default()).with_base_url(upstream_base));
    let proxy = spawn(app(state)).await;
    Harness { proxy, stub }
}

fn client() -> reqwest::Client {
    reqwest::Client::builder().no_proxy().build().unwrap()
}

#[tokio::test]
async fn non_stream_mirrors_reasoning() {
    let h = harness(Mode::Json, None).await;
    let response = client()
        .post(format!("{}/v1/chat/completions", h.proxy))
        .json(&json!({"model": "kilo-auto/free", "messages": [{"role": "user", "content": "hi"}]}))
        .send()
        .await
        .unwrap();
    assert_eq!(response.status(), 200);
    let value: Value = response.json().await.unwrap();
    assert_eq!(value["choices"][0]["message"]["content"], "pong");
    assert_eq!(
        value["choices"][0]["message"]["reasoning_content"],
        "because"
    );
}

#[tokio::test]
async fn stream_mirrors_reasoning_and_done() {
    let h = harness(Mode::Sse, None).await;
    let response = client()
        .post(format!("{}/v1/chat/completions", h.proxy))
        .json(&json!({"model": "kilo-auto/free", "stream": true, "messages": [{"role": "user", "content": "hi"}]}))
        .send()
        .await
        .unwrap();
    assert_eq!(response.status(), 200);
    assert!(
        response
            .headers()
            .get("content-type")
            .unwrap()
            .to_str()
            .unwrap()
            .contains("text/event-stream")
    );
    let body = response.text().await.unwrap();
    assert!(body.contains("\"reasoning_content\":\"hmm\""), "{body}");
    assert!(body.trim_end().ends_with("data: [DONE]"), "{body}");
}

#[tokio::test]
async fn paid_model_is_404() {
    let h = harness(Mode::Json, None).await;
    let response = client()
        .post(format!("{}/v1/chat/completions", h.proxy))
        .json(&json!({"model": "anthropic/claude-sonnet-4.5", "messages": [{"role": "user", "content": "hi"}]}))
        .send()
        .await
        .unwrap();
    assert_eq!(response.status(), 404);
    let value: Value = response.json().await.unwrap();
    assert_eq!(value["error"]["code"], "model_not_found");
}

#[tokio::test]
async fn requires_api_key_when_configured() {
    let h = harness(Mode::Json, Some("secret")).await;
    let response = client()
        .post(format!("{}/v1/chat/completions", h.proxy))
        .json(&json!({"model": "auto", "messages": [{"role": "user", "content": "hi"}]}))
        .send()
        .await
        .unwrap();
    assert_eq!(response.status(), 401);

    let response = client()
        .post(format!("{}/v1/chat/completions", h.proxy))
        .header("authorization", "Bearer secret")
        .json(&json!({"model": "auto", "messages": [{"role": "user", "content": "hi"}]}))
        .send()
        .await
        .unwrap();
    assert_eq!(response.status(), 200);
}

#[tokio::test]
async fn retries_after_429() {
    let h = harness(Mode::RateLimitOnce, None).await;
    let response = client()
        .post(format!("{}/v1/chat/completions", h.proxy))
        .json(&json!({"model": "kilo-auto/free", "messages": [{"role": "user", "content": "hi"}]}))
        .send()
        .await
        .unwrap();
    assert_eq!(response.status(), 200);
    assert_eq!(h.stub.calls.load(Ordering::SeqCst), 2);
}

#[tokio::test]
async fn shaping_reaches_upstream() {
    let h = harness(Mode::Json, None).await;
    let _ = client()
        .post(format!("{}/v1/chat/completions", h.proxy))
        .json(&json!({
            "model": "auto",
            "stream": false,
            "messages": [{"role": "user", "content": "hi"}],
            "tools": [{"type": "function", "function": {"name": "run", "parameters": {"type": "object"}}}]
        }))
        .send()
        .await
        .unwrap();
    let body = h.stub.last_body.lock().unwrap().clone().unwrap();
    assert_eq!(body["model"], "kilo-auto/free");
    assert_eq!(body["tools"].as_array().unwrap().len(), 1);
    let headers = h.stub.last_headers.lock().unwrap().clone().unwrap();
    assert_eq!(headers.get("http-referer").unwrap(), "https://kilo.ai/");
    assert_eq!(headers.get("x-title").unwrap(), "Kilo Code");
    assert_eq!(headers.get("authorization").unwrap(), "Bearer anonymous");
}

#[tokio::test]
async fn models_filters_paid_entries() {
    let h = harness(Mode::Json, None).await;
    let response = client()
        .get(format!("{}/v1/models", h.proxy))
        .send()
        .await
        .unwrap();
    assert_eq!(response.status(), 200);
    let value: Value = response.json().await.unwrap();
    let ids: Vec<&str> = value["data"]
        .as_array()
        .unwrap()
        .iter()
        .map(|item| item["id"].as_str().unwrap())
        .collect();
    assert_eq!(ids, vec!["kilo-auto/free", "stealth/glyph-cluster"]);
}

#[tokio::test]
async fn gate_allows_upstream_free_model() {
    let h = harness(Mode::Json, None).await;
    let response = client()
        .post(format!("{}/v1/chat/completions", h.proxy))
        .json(&json!({"model": "stealth/glyph-cluster", "messages": [{"role": "user", "content": "hi"}]}))
        .send()
        .await
        .unwrap();
    assert_eq!(response.status(), 200);
}
