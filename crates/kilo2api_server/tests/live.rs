//! 真打 Kilo 网关的冒烟测试（默认跳过）：
//!
//! ```bash
//! KILO2API_LIVE_TEST=1 cargo test -p kilo2api_server --test live -- --nocapture
//! ```

use axum::body::Body;
use kilo2api_core::Config;
use kilo2api_core::config::DEFAULT_MODEL;
use kilo2api_server::{AppState, app};
use serde_json::{Value, json};

async fn spawn_proxy() -> String {
    let state = AppState::new(Config::default()).expect("state");
    let listener = tokio::net::TcpListener::bind("127.0.0.1:0").await.unwrap();
    let addr = listener.local_addr().unwrap();
    tokio::spawn(async move {
        axum::serve(listener, app(state)).await.unwrap();
    });
    format!("http://{addr}")
}

fn client() -> reqwest::Client {
    reqwest::Client::builder().no_proxy().build().unwrap()
}

#[tokio::test]
async fn live_gateway_smoke() {
    if std::env::var("KILO2API_LIVE_TEST").as_deref() != Ok("1") {
        eprintln!("skip live test: set KILO2API_LIVE_TEST=1");
        return;
    }
    let proxy = spawn_proxy().await;

    let response = client()
        .post(format!("{proxy}/v1/chat/completions"))
        .json(&json!({
            "model": DEFAULT_MODEL,
            "max_tokens": 192,
            "messages": [{"role": "user", "content": "reply with exactly: pong"}]
        }))
        .send()
        .await
        .expect("non-stream request");
    assert_eq!(response.status(), 200);
    let value: Value = response.json().await.expect("json body");
    let message = &value["choices"][0]["message"];
    let content = message["content"].as_str().unwrap_or_default();
    let reasoning = message["reasoning_content"].as_str().unwrap_or_default();
    eprintln!(
        "non-stream model={} content={content:?} reasoning_len={}",
        value["model"],
        reasoning.len()
    );
    assert!(
        !content.trim().is_empty() || !reasoning.trim().is_empty(),
        "empty answer: {value}"
    );

    let response = client()
        .post(format!("{proxy}/v1/chat/completions"))
        .json(&json!({
            "model": DEFAULT_MODEL,
            "stream": true,
            "max_tokens": 192,
            "messages": [{"role": "user", "content": "count 1 to 3"}]
        }))
        .send()
        .await
        .expect("stream request");
    assert_eq!(response.status(), 200);
    let body = response.text().await.expect("stream body");
    eprintln!(
        "stream frames={} bytes={}",
        body.matches("data:").count(),
        body.len()
    );
    assert!(body.contains("data:"), "no SSE frames: {body}");
    assert!(body.contains("[DONE]"), "missing [DONE]: {body}");
    assert!(
        body.contains("\"content\":") || body.contains("\"reasoning"),
        "stream carried no payload: {body}"
    );

    // Body 类型只是为了让编译器确认 axum 可用（避免未使用导入）。
    let _ = Body::empty();
}
