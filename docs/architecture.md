# 架构

## 分层

```
crates/kilo2api_core      纯逻辑，不依赖任何 HTTP 运行时
crates/kilo2api_server    axum + reqwest（native）
crates/kilo2api_node      napi-rs（native，进程内被 Node 调用）
crates/kilo2api_worker    workers-rs（wasm32）
```

`core` 对外只暴露一个 HTTP 抽象：

```rust
fn send<'a>(&'a self, req: UpstreamRequest)
    -> Pin<Box<dyn Future<Output = Result<UpstreamResponse, TransportError>> + Send + 'a>>;
```

- native：`reqwest` 的 `bytes_stream()`；
- wasm：`worker::Fetch` + `Response::stream()`。

wasm 目标下 trait 与 `ByteStream` 都去掉 `Send` 约束（`cfg(target_arch = "wasm32")`）：
Workers 是单线程，`worker::ByteStream` 不是 `Send`。`crates/kilo2api_worker/src/lib.rs` 顶部有
`#![cfg(target_arch = "wasm32")]`，host 目标下整个 crate 为空，这样 workspace 级
`cargo clippy --all-targets` 不会被 wasm 类型约束卡住。

`server` 与 `node` 各有一份约 50 行的 `ReqwestTransport`。没有把它下沉到 core，是因为
core 一旦依赖 reqwest，wasm 目标也会被拖上整条 TLS 栈。

## 请求链路

```
客户端请求
  → 鉴权（API_KEY，逗号分隔，空则不校验）
  → gate::resolve（模型别名 / 免费闸门 / messages 非空）
  → shape::build（覆盖 model、补 stream_options、清洗消息）
  → Upstream::chat（重试 429/5xx，Retry-After 优先）
  → 200：stream 走 SseMirror；非 stream 走 decorate_json 或 SseCollector
  → 非 200：error::upstream_error_body 翻成 OpenAI 错误体
```

## 模型闸门

1. 空 `model` → `DEFAULT_MODEL`（`kilo-auto/free`）；
2. 别名（`auto`/`free`/`kilo`/`default`…）→ `kilo-auto/free`；
3. 静态免费规则 `is_free_id`：`kilo-auto/free`、`openrouter/free`、`*:free`；
4. 静态不命中时问上游 `isFree`：
   - native：`Gate::known_free` 闭包读 `Catalog` 维护的 `free_ids`；
   - worker：thread_local 的 `FREE_IDS`，由 `refresh_models` 刷新；
5. 仍不命中 → 404 `model_not_found`。

**闸门与 `/v1/models` 必须用同一份数据**：两边都在“闸门拒绝后”主动刷一次列表，
否则 `stealth/glyph-cluster` 这种没有 `:free` 后缀的免费模型第一次调用会被误拒。

## 请求整形

`shape::build` 只做四件事，其余字段透传：

- 覆盖 `model`；
- `stream: true` 且没有 `stream_options` 时补 `{"include_usage": true}`；
- 删除 `api_key` / `apiKey` / `metadata`；
- 消息清洗：`reasoning_content` 改名成 `reasoning`（不丢思考内容），
  `reasoning` / `reasoning_details` 保留，空 `content` 补 `""`，
  `tool_calls[].function.arguments` 是对象则序列化成字符串。

`serde_json` 默认不转义 `<`/`>`/`&`，与 JS `JSON.stringify` 字节一致。

## SSE

- `SseMirror::push(&[u8]) -> Vec<u8>`：内部保留半帧，按行处理 `data:`、注释行、空行；
  每个 `delta` 补 `reasoning_content`（仅有 `reasoning` 且缺 `reasoning_content` 时）；
  `[DONE]` 置终止位。单测覆盖“帧切在任意字节边界”。
- `SseCollector`：把 SSE 聚合成非流式对象（上游给流但客户端要 JSON 时）。
- `decorate_json`：上游给完整 JSON 时补 `message.reasoning_content`。

server 侧用 `futures_util::stream::unfold` 把 `ByteStream + SseMirror` 变成 axum 的
`Body::from_stream`；worker 侧同样 unfold，但输出 `Result<Vec<u8>, worker::Error>` 给
`worker::Response::from_stream`。

## 重试

- 最多 3 次；传输错误、429、5xx 才重试（400/401 立刻返回）；
- `Retry-After` 优先（解析秒数，上限 10 秒），否则 300/600/1200ms 退避；
- 失败返回 `UpstreamError::Status { status, body, retry_after }`，各目标翻译成 OpenAI 错误体；
- native 用 `tokio::time::sleep`；wasm 没有 tokio，退化为立即重试（次数不变）。

## 各目标入口

- **server**：`axum` 路由 `/v1/chat/completions`、`/v1/models`、`/health`、`/ip`；
  流式用 `Body::from_stream`；`PROXY_URL` 交给 `reqwest::Proxy::all`。
- **node**：导出 `configure` / `chatStream` / `chat` / `models` / `health`；
  `chatStream` 用 `ThreadsafeFunction<String, _, String, Status, false>`（`CalleeHandled=false`，
  JS 回调只收一个 chunk 参数）；`chat` 返回 `{ status, body }`。
- **worker**：`#[event(fetch)]` 路由；`worker::Fetch` 上游；`Response::from_stream` 输出；
  `PROXY_URL` 忽略，`/ip` 用 `request.cf`；没有 tokio。

## Vercel 薄层

`api/index.js` 只做路由、鉴权、SSE 写出，`require("./bin/kilo2api.linux-x64-gnu.node")`：

- 没有子进程、没有 stdio 桥、没有 /tmp 拷贝；
- 首帧到达时才写 `text/event-stream` 头，避免校验错误被当成流；
- `vercel.json` 用 `includeFiles: bin/*.node` 把 addon 打进函数。
