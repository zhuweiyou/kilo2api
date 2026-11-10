//! 运行配置：对外只有四个环境变量，其余全是内置常量。

use std::time::Duration;

/// Kilo AI Gateway 的 OpenAI 兼容入口（官方客户端同款）。
pub const DEFAULT_GATEWAY_BASE_URL: &str = "https://ai-gateway.kilo.ai/api/v1";
/// 官方客户端未登录时的默认模型。
pub const DEFAULT_MODEL: &str = "kilo-auto/free";
/// 未登录时发给上游的 Bearer 值。
pub const ANONYMOUS_TOKEN: &str = "anonymous";
/// 与官方客户端一致的 UA。
pub const DEFAULT_USER_AGENT: &str = "opencode-kilo-provider/7.0.0";
/// 对应 `X-KILOCODE-EDITORNAME`。
pub const DEFAULT_EDITOR_NAME: &str = "Kilo CLI 7.0.0";

/// 建连 + TLS + 等响应头的超时。
pub const CONNECT_TIMEOUT: Duration = Duration::from_secs(90);
/// 429/5xx 的最大尝试次数（含首次）。
pub const MAX_ATTEMPTS: usize = 3;
/// 模型列表缓存时长。
pub const MODEL_CACHE_TTL: Duration = Duration::from_secs(600);
/// 只走匿名免费通道。
pub const FREE_ONLY: bool = true;

pub const CHAT_PATH: &str = "/chat/completions";
pub const MODELS_PATH: &str = "/models";

const DEFAULT_PORT: u16 = 8080;

#[derive(Debug, thiserror::Error)]
pub enum ConfigError {
    #[error("{0}")]
    Invalid(String),
}

/// 启动时定下来的配置快照。
#[derive(Clone, Debug)]
pub struct Config {
    /// 本地入口的鉴权密钥；空表示不校验。
    pub api_keys: Vec<String>,
    pub debug: bool,
    pub port: u16,
    /// 单条出口代理（http/https/socks5），空表示直连。
    pub proxy_url: Option<String>,
}

impl Default for Config {
    fn default() -> Self {
        Self {
            api_keys: Vec::new(),
            debug: false,
            port: DEFAULT_PORT,
            proxy_url: None,
        }
    }
}

impl Config {
    /// 从 `PORT` / `API_KEY` / `DEBUG` / `PROXY_URL` 读取配置。
    #[cfg(not(target_arch = "wasm32"))]
    pub fn from_env() -> Result<Self, ConfigError> {
        let proxy_url = std::env::var("PROXY_URL")
            .ok()
            .map(|value| value.trim().to_owned());
        let proxy_url = match proxy_url.as_deref() {
            Some(value) if !value.is_empty() => {
                validate_proxy_url(value)?;
                Some(value.to_owned())
            }
            _ => None,
        };
        Ok(Self {
            api_keys: split_keys(std::env::var("API_KEY").unwrap_or_default().as_str()),
            debug: std::env::var("DEBUG")
                .map(|value| value == "true")
                .unwrap_or(false),
            port: std::env::var("PORT")
                .ok()
                .and_then(|value| value.trim().parse::<u16>().ok())
                .filter(|port| *port > 0)
                .unwrap_or(DEFAULT_PORT),
            proxy_url,
        })
    }

    /// `Authorization` / `X-API-Key` 的 token 是否命中任一密钥。
    pub fn authorized(&self, token: &str) -> bool {
        if self.api_keys.is_empty() {
            return true;
        }
        let token = token.trim();
        self.api_keys.iter().any(|key| key == token)
    }
}

#[cfg(not(target_arch = "wasm32"))]
fn split_keys(raw: &str) -> Vec<String> {
    raw.split(',')
        .map(str::trim)
        .filter(|value| !value.is_empty())
        .map(str::to_owned)
        .collect()
}

#[cfg(not(target_arch = "wasm32"))]
fn validate_proxy_url(raw: &str) -> Result<(), ConfigError> {
    let (scheme, rest) = raw
        .split_once("://")
        .ok_or_else(|| ConfigError::Invalid(format!("PROXY_URL 缺少协议前缀: {raw:?}")))?;
    let scheme = scheme.to_ascii_lowercase();
    if !matches!(scheme.as_str(), "http" | "https" | "socks5" | "socks5h") {
        return Err(ConfigError::Invalid(format!(
            "PROXY_URL 只支持 http/https/socks5，当前协议为 {scheme:?}"
        )));
    }
    if rest.trim_matches('/').is_empty() {
        return Err(ConfigError::Invalid(format!(
            "PROXY_URL 缺少 host: {raw:?}"
        )));
    }
    Ok(())
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn defaults_are_stable() {
        let cfg = Config::default();
        assert_eq!(cfg.port, 8080);
        assert!(cfg.api_keys.is_empty());
        assert!(!cfg.debug);
        assert!(cfg.proxy_url.is_none());
        assert!(cfg.authorized("anything"));
    }

    #[test]
    fn splits_keys() {
        let keys = split_keys(" a, b ,, c ");
        assert_eq!(keys, vec!["a", "b", "c"]);
        let cfg = Config {
            api_keys: keys,
            ..Config::default()
        };
        assert!(cfg.authorized(" b "));
        assert!(!cfg.authorized("d"));
    }

    #[test]
    fn validates_proxy_scheme() {
        assert!(validate_proxy_url("socks5://127.0.0.1:1080").is_ok());
        assert!(validate_proxy_url("http://user:pass@host:8080").is_ok());
        assert!(validate_proxy_url("vmess://abc").is_err());
        assert!(validate_proxy_url("127.0.0.1:1080").is_err());
        assert!(validate_proxy_url("socks5://").is_err());
    }
}
