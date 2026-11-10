//! kilo2api standalone server：把 core 的逻辑挂到 axum 上。

pub mod catalog;
pub mod routes;
pub mod transport;

use std::sync::Arc;

use kilo2api_core::config::{DEFAULT_MODEL, FREE_ONLY};
use kilo2api_core::{Config, Gate, Upstream};

pub struct AppState {
    pub cfg: Arc<Config>,
    pub upstream: Arc<Upstream>,
    pub transport: Arc<transport::ReqwestTransport>,
    pub catalog: Arc<catalog::Catalog>,
    pub gate: Arc<Gate>,
}

impl AppState {
    pub fn new(cfg: Config) -> Result<Self, String> {
        let transport = transport::ReqwestTransport::new(cfg.proxy_url.as_deref())?;
        let upstream = Upstream::new(&cfg);
        let catalog = Arc::new(catalog::Catalog::new());
        let free_ids = catalog.free_ids();
        let mut gate = Gate::new(FREE_ONLY, DEFAULT_MODEL);
        gate.known_free = Some(Arc::new(move |model: &str| {
            free_ids
                .read()
                .map(|set| set.contains(model))
                .unwrap_or(false)
        }));
        Ok(Self {
            cfg: Arc::new(cfg),
            upstream: Arc::new(upstream),
            transport: Arc::new(transport),
            catalog,
            gate: Arc::new(gate),
        })
    }

    /// 测试/自建镜像用：替换上游客户端（含 base_url）。
    pub fn with_upstream(mut self, upstream: Upstream) -> Self {
        self.upstream = Arc::new(upstream);
        self
    }

    /// 闸门拒绝后拉一次模型列表，让上游 `isFree` 但没有 `:free` 后缀的模型能通过。
    pub async fn refresh_catalog(&self) {
        let _ = self.catalog.models(&self.upstream, &*self.transport).await;
    }
}

/// 组装 axum 应用。
pub fn app(state: AppState) -> axum::Router {
    routes::router(Arc::new(state))
}
