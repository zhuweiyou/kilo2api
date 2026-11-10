//! kilo2api 独立服务入口：本地或 Docker 运行。

use kilo2api_core::Config;
use kilo2api_server::{AppState, app};

#[tokio::main]
async fn main() {
    tracing_subscriber::fmt()
        .with_env_filter(
            tracing_subscriber::EnvFilter::try_from_default_env()
                .unwrap_or_else(|_| tracing_subscriber::EnvFilter::new("info")),
        )
        .init();

    let cfg = match Config::from_env() {
        Ok(cfg) => cfg,
        Err(error) => {
            eprintln!("配置错误: {error}");
            std::process::exit(2);
        }
    };

    let state = match AppState::new(cfg) {
        Ok(state) => state,
        Err(error) => {
            eprintln!("初始化失败: {error}");
            std::process::exit(2);
        }
    };

    let addr = format!("0.0.0.0:{}", state.cfg.port);
    let listener = match tokio::net::TcpListener::bind(&addr).await {
        Ok(listener) => listener,
        Err(error) => {
            eprintln!("监听 {addr} 失败: {error}");
            std::process::exit(2);
        }
    };

    tracing::info!(
        version = kilo2api_core::VERSION,
        upstream = %state.upstream.base_url,
        proxy = state.cfg.proxy_url.is_some(),
        "kilo2api listening on {addr}"
    );

    if let Err(error) = axum::serve(listener, app(state)).await {
        eprintln!("服务退出: {error}");
        std::process::exit(1);
    }
}
