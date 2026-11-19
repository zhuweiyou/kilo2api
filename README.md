# kilo2api

把 [Kilo AI Gateway](https://kilo.ai/docs/gateway) 变成 OpenAI 兼容 API 的代理。

- **核心是 Go 二进制**：本地 / Docker / Vercel 都用同一个二进制（`kilo2api`）。
- **Vercel 薄层是 Node**：`api/index.js` 只做路由、鉴权、SSE 转发，首次请求时 `spawn` Go 二进制（`-stdio` JSON-RPC）。
- 同一份二进制两种模式：本地/Docker 跑 HTTP，Vercel 由 Node 以 stdio 拉起。

## 结构

```
cmd/kilo2api           入口：HTTP 服务 / -stdio RPC
internal/config        配置与环境变量
internal/kilo          核心：闸门、整形、SSE、上游、模型缓存、IP
internal/httpapi       go-chi HTTP 路由（本地 / Docker）
internal/rpc           JSON-RPC stdio（Vercel 薄层调用）
api/index.js           Vercel 薄层（路由 / 鉴权 / SSE 转发）
Makefile               构建 / 测试 / lint / Docker / Vercel 构建脚本
docker/                Dockerfile + compose
```

## 本地运行

```bash
make build          # 编译 bin/kilo2api（版本号自动注入）
PORT=8080 API_KEY=sk-xxx ./bin/kilo2api
```

```bash
curl http://127.0.0.1:8080/health
curl -N http://127.0.0.1:8080/v1/chat/completions \
  -H "Authorization: Bearer sk-xxx" -H "Content-Type: application/json" \
  -d '{"model":"auto","stream":true,"messages":[{"role":"user","content":"hi"}]}'
```

## Docker

```bash
docker build -f docker/Dockerfile -t kilo2api:local .
docker run -d -p 8080:8080 -e API_KEY=sk-xxx kilo2api:local
# 或
docker compose -f docker/docker-compose.yml up -d --build
```

## Vercel

1. 导入仓库；
2. 设置环境变量 `API_KEY`（可选）；
3. Deploy。`make build-vercel` 会编译 `bin/kilo2api`，`api/index.js` 首次请求时 spawn 它。

## 接口

| 方法 | 路径 | 说明 |
| --- | --- | --- |
| POST | `/v1/chat/completions` | 对话，支持 stream / 工具调用 / 图片输入 |
| GET | `/v1/models` | 模型列表（只含免费模型，标准格式含 context_length / architecture） |
| GET | `/health` | 状态、版本 |
| GET | `/ip` | 出口 IP（Cloudflare trace） |

别名：`/chat/completions`、`/models`。

## 环境变量

| 变量 | 默认 | 说明 |
| --- | --- | --- |
| `PORT` | `8080` | 监听端口（本地 / Docker） |
| `API_KEY` | 空 | 鉴权密钥，逗号分隔多个；空表示不校验 |
| `DEBUG` | `false` | 调试日志 |
| `PROXY_URL` | 空 | 单机模式可选 HTTP 出口代理（http/https/socks5） |
| `KILO2API_BASE_URL` | 官方网关 | 覆盖上游地址 |
| `KILO2API_CONNECT_TIMEOUT_MS` | `90000` | 建连 / 等响应头超时 |
| `KILO2API_TIMEOUT_MS` | `300000` | 单次请求总超时（对齐 Vercel 免费计划 5 分钟） |

设置 `API_KEY` 后，`/v1/chat/completions` 与 `/v1/models` 都需要 `Authorization: Bearer <key>`；`/health`、`/ip` 公开。

## CI / 发布

- `.github/workflows/static-checks.yml`：push main / PR / 手动 → `golangci-lint` + `make fmt-check vet test` + `make build`；PR 不构建镜像。
- `.github/workflows/publish-image.yml`：push main / `v*` tag → 双架构镜像（amd64 / arm64 原生 runner 各自构建，合并 manifest），推送 `ghcr.io/<repo>`。
- `.github/workflows/release-tag.yml`：push main 自动发 `v0.1.N`（测试门禁 → 打 tag → 构建 linux amd64/arm64 二进制 + `SHA256SUMS` → GitHub Release → 触发镜像发布）。
