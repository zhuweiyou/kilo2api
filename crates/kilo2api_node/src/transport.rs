//! reqwest 传输实现（napi 目标）。与 server 里的实现同形，避免把 reqwest
//! 依赖塞进 core——worker 目标只认 `worker::Fetch`。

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
            builder = builder.proxy(reqwest::Proxy::all(proxy).map_err(|error| error.to_string())?);
        }
        let client = builder.build().map_err(|error| error.to_string())?;
        Ok(Self { client })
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
