//! reqwest 传输实现：负责 TLS、连接池、超时与 `PROXY_URL` 出口。

use std::future::Future;
use std::pin::Pin;
use std::time::Duration;

use futures_util::StreamExt;
use kilo2api_core::config::CONNECT_TIMEOUT;
use kilo2api_core::transport::{
    ByteStream, HttpTransport, TransportError, UpstreamRequest, UpstreamResponse,
};

pub struct ReqwestTransport {
    client: reqwest::Client,
}

impl ReqwestTransport {
    pub fn new(proxy_url: Option<&str>) -> Result<Self, String> {
        let mut builder = reqwest::Client::builder()
            .connect_timeout(CONNECT_TIMEOUT)
            .pool_idle_timeout(Duration::from_secs(90))
            .pool_max_idle_per_host(16);
        if let Some(proxy) = proxy_url {
            let proxy = reqwest::Proxy::all(proxy).map_err(|error| error.to_string())?;
            builder = builder.proxy(proxy);
        }
        let client = builder.build().map_err(|error| error.to_string())?;
        Ok(Self { client })
    }
}

impl ReqwestTransport {
    /// 查询直连/代理出口 IP（`/ip` 端点用）。
    pub async fn outbound_ip(&self) -> Result<String, String> {
        let response = tokio::time::timeout(
            Duration::from_secs(8),
            self.client.get("https://api.ipify.org").send(),
        )
        .await
        .map_err(|_| "ip lookup timed out".to_owned())?
        .map_err(|error| error.to_string())?;
        let text = response.text().await.map_err(|error| error.to_string())?;
        let ip = text.trim().to_owned();
        if ip.is_empty() {
            return Err("ip lookup returned empty body".to_owned());
        }
        Ok(ip)
    }
}

impl HttpTransport for ReqwestTransport {
    fn send<'a>(
        &'a self,
        request: UpstreamRequest,
    ) -> Pin<Box<dyn Future<Output = Result<UpstreamResponse, TransportError>> + Send + 'a>> {
        Box::pin(async move {
            let mut builder = self.client.request(request.method, &request.url);
            for (name, value) in &request.headers {
                builder = builder.header(name.as_str(), value.as_str());
            }
            if let Some(body) = request.body {
                builder = builder.body(body);
            }
            let response = builder
                .send()
                .await
                .map_err(|error| TransportError::new(error.to_string()))?;
            let status = response.status().as_u16();
            let headers = response.headers().clone();
            let body: ByteStream = Box::pin(
                response
                    .bytes_stream()
                    .map(|item| item.map_err(|error| TransportError::new(error.to_string()))),
            );
            Ok(UpstreamResponse {
                status,
                headers,
                body,
            })
        })
    }
}
