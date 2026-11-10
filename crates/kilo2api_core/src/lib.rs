//! kilo2api 的共享核心：配置常量、模型闸门、请求整形、SSE 镜像、上游编排。
//!
//! 这个 crate 不绑定任何 HTTP 运行时：native 目标用 reqwest 实现 `HttpTransport`，
//! worker 目标用 `worker::Fetch` 实现同一个 trait，业务逻辑只写一遍。

pub mod config;
pub mod error;
pub mod gate;
pub mod model;
pub mod retry;
pub mod shape;
pub mod sse;
pub mod transport;
pub mod upstream;
pub mod util;

pub use config::{Config, ConfigError};
pub use gate::{Gate, GateError};
pub use model::ModelInfo;
pub use transport::{ByteStream, HttpTransport, TransportError, UpstreamRequest, UpstreamResponse};
pub use upstream::{Upstream, UpstreamError};

/// 构建期注入的版本号；未注入时为 `dev`。
pub const VERSION: &str = match option_env!("KILO2API_VERSION") {
    Some(version) => version,
    None => "dev",
};
