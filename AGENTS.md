# AGENTS.md

给维护者和 AI 看的开发细节。用户文档在 [README.md](README.md)，实现细节在 [docs/](docs/)。

- [docs/architecture.md](docs/architecture.md)：传输抽象、闸门、整形、SSE、重试、各目标入口
- [docs/upstream.md](docs/upstream.md)：上游实测结论、官方客户端常量
- [docs/build.md](docs/build.md)：三种产物的构建命令与分发形态

## 仓库结构

```
crates/kilo2api_core     纯逻辑：配置常量、闸门、整形、SSE、错误、重试、上游编排
crates/kilo2api_server   axum + reqwest，[[bin]] name = "kilo2api"
crates/kilo2api_node     napi-rs cdylib，Vercel 函数直接 require
crates/kilo2api_worker   workers-rs，wasm32 目标
api/index.js             Vercel 薄层：路由、鉴权、SSE 写出
scripts/build_node.sh    产出 bin/kilo2api.linux-x64-gnu.node（本地/CI 编译）
scripts/fetch_node.sh    Vercel 构建期下载 release 里的 addon（不编译）
```

依赖方向：`kilo2api_core → {server, node, worker}`。core 不依赖任何 HTTP 运行时；
`server` 与 `node` 各有一份约 50 行的 `ReqwestTransport`，避免 reqwest 拖进 wasm 目标。

## 命名约定

- crate 目录 = package 名：`crates/kilo2api_core`、`crates/kilo2api_server`、`crates/kilo2api_node`、`crates/kilo2api_worker`；导入名 `use kilo2api_core::...`；构建用 `-p kilo2api_server`。
- **对外产物统一叫 `kilo2api`，不带角色后缀**：

  | 产物 | 名字 |
  | --- | --- |
  | server 二进制 | `kilo2api`（`[[bin]] name = "kilo2api"`） |
  | Docker 镜像 | `ghcr.io/zhuweiyou/kilo2api:latest` |
  | Release 二进制 | `kilo2api_linux_amd64`、`kilo2api_linux_arm64`（架构后缀必须有） |
  | Vercel addon | `kilo2api.linux-x64-gnu.node`（`napi.binaryName = "kilo2api"`） |
  | Worker 包 / 脚本名 | `kilo2api.zip` / `kilo2api` |

- 内部 lib target 名仍是 `kilo2api_node`、`kilo2api_worker`（Rust 标识符要求），脚本负责改名成上面的分发名。
- Worker 脚本名会变成 `<name>.<subdomain>.workers.dev` 的子域，**不能带下划线**，所以是 `kilo2api`。
- 文件与脚本名统一下划线：`scripts/build_node.sh`（本地/CI 编译）、`scripts/fetch_node.sh`（Vercel 只下载）。工具固定名（`Cargo.toml`、`rust-toolchain.toml`、`Dockerfile`、`vercel.json`、`.github/workflows/*.yml`）保持原样。

## 配置

只有四个环境变量，都在 `crates/kilo2api_core/src/config.rs`：

- `PORT`：非法值回落 8080；
- `API_KEY`：逗号分隔多个，空表示不校验；
- `DEBUG`：字面量 `"true"` 才开；
- `PROXY_URL`：`http/https/socks5`，非法协议直接启动失败。

其余全是常量（上游地址、默认模型、匿名牌、UA、编辑器名、90s 超时、3 次重试、10 分钟模型缓存）。
`Config::from_env` 只编译到 native；Worker 用 `wrangler.toml` 的 vars/secrets 自己构造鉴权。

## 容易踩的坑

1. **wasm 目标没有 `Send`**：`worker::ByteStream` 不是 `Send`，core 的 trait 与 `ByteStream`
   在 `cfg(target_arch = "wasm32")` 下去掉 `Send`；`crates/kilo2api_worker/src/lib.rs` 顶部有
   `#![cfg(target_arch = "wasm32")]`，host 目标下该 crate 为空，否则 workspace 级
   `clippy --all-targets` 会失败。真正校验 worker 要用
   `cargo clippy -p kilo2api_worker --target wasm32-unknown-unknown`。
2. **napi 的 ThreadsafeFunction 默认是 error-first**：`ThreadsafeFunction<String, _, String, Status, false>`
   的最后一个 `false` 是 `CalleeHandled`；开了才是 `(err, data)` 两参回调。我们关掉它，
   JS 侧 `chatStream(body, (chunk) => ...)` 只收一个参数。
3. **闸门与 `/v1/models` 必须同源**：免费模型有 `:free` 后缀、`kilo-auto/free`、`openrouter/free`
   三类静态规则，另外还有上游 `isFree=true` 却没有后缀的（`stealth/glyph-cluster`）。
   两边都用 catalog/`FREE_IDS`，且闸门拒绝后会主动刷一次列表。
4. **`reasoning_content` 不删只改名**：输入消息里的 `reasoning_content` 要变成 `reasoning`，
   否则客户端回传上一轮响应时思考内容会丢；`reasoning_details` 原样保留（带 thinking signature）。
5. **Worker 没有 tokio**：重试间隔在 wasm 下退化为立即重试，次数仍是 3；`PROXY_URL` 忽略。

## CI 与发布

> 当前 `.github/workflows/*.yml` 以 `.yml.bak` 保存（暂不启用 Actions，等仓库公开/需要时改回 `.yml`）。


| 触发 | workflow | 做什么 |
| --- | --- | --- |
| push `main` | `publish_image.yml` | 只构建多架构镜像（amd64 原生 + arm64 原生 runner，digest 合并），不产出 release 资产 |
| 网页填表（选 patch/minor/major） | `release.yml` | 读最近 `v*` tag → 累加 → 校验 tag 不存在 → 构建三种产物 → `gh release create` |
| release 完成后 | `release.yml` 的 image job | `gh workflow run publish_image.yml --ref <tag> -f tag=<tag>`，产出带版本号的镜像 |
| pull request | `ci.yml` | fmt + clippy（host/wasm）+ `cargo test` + addon 的 `node --test` |
| Vercel 构建 | `scripts/fetch_node.sh` | 从 release 下载 `kilo2api.linux-x64-gnu.node`，不编译 |

- release 资产：`kilo2api_linux_amd64`、`kilo2api_linux_arm64`、`kilo2api.linux-x64-gnu.node`、`kilo2api.zip`、`SHA256SUMS`；
- Worker 部署由用户自己完成：下载 `kilo2api.zip` → `wrangler secret put API_KEY` → `wrangler deploy`（README 说明）；
- 没有 npm 发布步骤；
- 版本号只在构建期通过 `KILO2API_VERSION` 注入，源码里不留版本常量。

## 测试

```bash
cargo fmt --all --check
cargo clippy --workspace --all-targets -- -D warnings
cargo clippy -p kilo2api_worker --target wasm32-unknown-unknown -- -D warnings
cargo test --workspace
KILO2API_LIVE_TEST=1 cargo test -p kilo2api_server --test live -- --nocapture
node --test crates/kilo2api_node/test/stream.test.mjs    # 需先构建 addon
node scripts/local_vercel_test.mjs                       # 本地跑一遍 Vercel 薄层（api/index.js）
```

覆盖范围：

- core：闸门（静态 / isFree / 付费 404）、整形（reasoning 改名、arguments 归一、stream_options）、
  SSE 半帧切分、聚合、错误映射、`Retry-After`、模型列表 `isFree` 优先级；
- server：假上游 + 真实 HTTP 的 8 个集成用例（流式 / 非流式 / 404 / 401 / 429 重试 / 整形 / 过滤 / isFree 放行）；
- node：`node --test` 覆盖 `chatStream`、`chat`、闸门 404、官方头、列表过滤；
- worker：core 复用 + wasm 目标 clippy，线上冒烟靠 `wrangler dev`。

## 版本号

`kilo2api_core::VERSION` 来自编译期环境变量 `KILO2API_VERSION`，默认 `dev`：

```bash
KILO2API_VERSION=0.1.0 cargo build --release -p kilo2api_server
```

Dockerfile 用 `ARG VERSION` → `ENV KILO2API_VERSION` 传入；`/health` 透出。
