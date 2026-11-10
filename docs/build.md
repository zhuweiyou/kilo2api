# 构建与发布

## 工具链

- Rust `1.99.1`（`rust-toolchain.toml` 固定），edition 2024；
- wasm 目标：`rustup target add wasm32-unknown-unknown`；
- Worker 打包：`cargo install worker-build`。

## 命名约定（产物）

| 产物 | 名字 |
| --- | --- |
| server 二进制 | `kilo2api` |
| Docker 镜像 | `ghcr.io/zhuweiyou/kilo2api:latest` |
| Release 里的二进制 | `kilo2api_linux_amd64`、`kilo2api_linux_arm64` |
| Vercel addon | `kilo2api.linux-x64-gnu.node` |
| Worker 包 | `kilo2api.zip`（内含 `shim.mjs`、`kilo2api_worker.wasm`、`wrangler.toml`） |
| Worker 脚本名 | `kilo2api`（决定 `kilo2api.<subdomain>.workers.dev`，不能带下划线） |

Rust 内部的 lib target 名仍是 `kilo2api_node` / `kilo2api_worker`（标识符要求），
脚本负责把中间产物改名成上面的分发名。

## 三种产物

### 1. 二进制 + 镜像

```bash
cargo build --release -p kilo2api_server
# target/release/kilo2api

docker build -t kilo2api:local .
docker build --build-arg VERSION=0.1.0 -t kilo2api:0.1.0 .
```

镜像多架构：`linux/amd64` + `linux/arm64`，arm64 用原生 runner 构建；日常用 `:latest`，发布 release 时 workflow 会另打 `:vX.Y.Z`。

### 2. Vercel addon

```bash
bash scripts/build_node.sh
# bin/kilo2api.linux-x64-gnu.node
```

脚本三种模式：

1. `KILO2API_NODE_URL`：直接下载 Release 资产（Vercel 用 `scripts/fetch_node.sh`，不编译）；
2. `KILO2API_NODE_BIN`：用本地已有文件；
3. 都没有：Linux x86_64 本机 cargo 编译，其它平台走 `rust:bookworm` 容器。

发布形态：Release 资产 `kilo2api.linux-x64-gnu.node`，稳定地址
`https://github.com/zhuweiyou/kilo2api/releases/latest/download/kilo2api.linux-x64-gnu.node`。
`.node` 不进 git。

### 3. Cloudflare Worker

```bash
cd crates/kilo2api_worker && worker-build --release
# build/worker/shim.mjs + kilo2api_worker.wasm
```

打包成 `kilo2api.zip`：

```
kilo2api.zip
├── shim.mjs
├── kilo2api_worker.wasm
└── wrangler.toml      # name = "kilo2api"，main = "shim.mjs"
```

wasm 是真正的 WebAssembly（`magic = 00 61 73 6d`，导入表里有 `__wbindgen_placeholder__`），
在 V8 isolate 里通过 wasm-bindgen 调用 host 的 `fetch` / `ReadableStream`。
`wrangler` 只负责打包上传，编译由 `worker-build` 完成。

## 发布流程

> 现阶段 workflow 文件以 `.yml.bak` 存放，未启用；启用时去掉后缀即可。


| 触发 | 动作 | 产出 |
| --- | --- | --- |
| push `main` | `publish_image.yml` | 多架构镜像 `:latest` + `:<sha>` 派生 tag |
| 网页填表 `release.yml`（选 patch/minor/major） | 自动累加 tag → 构建 → 建 Release | `kilo2api_linux_amd64`、`kilo2api_linux_arm64`、`kilo2api.linux-x64-gnu.node`、`kilo2api.zip`、`SHA256SUMS` |
| release 完成 | 派发 `publish_image.yml --ref <tag> -f tag=<tag>` | 带版本号的镜像 tag |
| Worker 部署 | 用户自行操作（见 README） | 下载 `kilo2api.zip` → `wrangler deploy` |
| Vercel 构建 | `scripts/fetch_node.sh` | 下载 `kilo2api.linux-x64-gnu.node`（不编译）→ 部署函数 |
| pull request | `ci.yml` | fmt / clippy（host + wasm）/ test / addon 冒烟 |

`release.yml` 的版本推导：取最近的 `v*` tag，按选择累加，检查 tag 不存在后创建；
Release 正文用 `gh release create --generate-notes`。仓库不负责部署 Worker，也不做 npm 发布。

## 版本号

编译期环境变量注入：

```bash
KILO2API_VERSION=0.1.0 cargo build --release -p kilo2api_server
```

Dockerfile 通过 `ARG VERSION` → `ENV KILO2API_VERSION` 传进去；`/health` 透出。
