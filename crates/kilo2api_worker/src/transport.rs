#![cfg(target_arch = "wasm32")]

//! worker::Fetch 实现 `HttpTransport`：Workers 里没有 reqwest，出站只能用 fetch。

use std::future::Future;
use std::pin::Pin;

use bytes::Bytes;
use futures_util::StreamExt;
use http::{HeaderMap, Method};
use kilo2api_core::transport::{
    ByteStream, HttpTransport, TransportError, UpstreamRequest, UpstreamResponse,
};
use worker::{Fetch, Headers, Request as WorkerRequest, RequestInit};

pub struct WorkerTransport;

impl WorkerTransport {
    pub fn new() -> Self {
        Self
    }
}

impl Default for WorkerTransport {
    fn default() -> Self {
        Self::new()
    }
}

impl HttpTransport for WorkerTransport {
    fn send<'a>(
        &'a self,
        request: UpstreamRequest,
    ) -> Pin<Box<dyn Future<Output = Result<UpstreamResponse, TransportError>> + 'a>> {
        Box::pin(async move {
            let headers = Headers::new();
            for (name, value) in &request.headers {
                headers
                    .set(name, value)
                    .map_err(|error| TransportError::new(error.to_string()))?;
            }
            let mut init = RequestInit::new();
            init.with_method(match request.method {
                Method::POST => worker::Method::Post,
                Method::GET => worker::Method::Get,
                _ => worker::Method::Get,
            });
            init.with_headers(headers);
            if let Some(body) = request.body {
                // 请求体是 JSON，按 UTF-8 字符串交给 fetch 即可。
                init.with_body(Some(String::from_utf8_lossy(&body).into_owned().into()));
            }
            let worker_request = WorkerRequest::new_with_init(&request.url, &init)
                .map_err(|error| TransportError::new(error.to_string()))?;
            let mut response = Fetch::Request(worker_request)
                .send()
                .await
                .map_err(|error| TransportError::new(error.to_string()))?;
            let status = response.status_code();
            let headers = to_http_headers(response.headers());
            let stream = response
                .stream()
                .map_err(|error| TransportError::new(error.to_string()))?;
            let body: ByteStream = Box::pin(stream.map(|item| {
                item.map(Bytes::from)
                    .map_err(|error| TransportError::new(error.to_string()))
            }));
            Ok(UpstreamResponse {
                status,
                headers,
                body,
            })
        })
    }
}

fn to_http_headers(headers: &Headers) -> HeaderMap {
    let mut map = HeaderMap::new();
    for (name, value) in headers.entries() {
        let Ok(name) = http::HeaderName::from_bytes(name.as_bytes()) else {
            continue;
        };
        let Ok(value) = http::HeaderValue::from_str(&value) else {
            continue;
        };
        map.append(name, value);
    }
    map
}
