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

## 一键部署（Vercel 网关 + 多节点）

```bash
# 交互式：打开浏览器创建 Vercel Token，然后自动部署 1 个网关 + 5 个节点
./bin/kilo2api -deploy -nodes 5

# 非交互
VERCEL_TOKEN=xxx ./bin/kilo2api -deploy -nodes 5 -api-key sk-xxx
```

- 直接用 **Vercel REST API**（不依赖 vercel CLI / Node SDK）；
- 每个节点/网关都是同一个仓库源码，仅靠环境变量 `MODE=node|gateway` 区分；
- 项目名随机：`kilo2api-gateway-<随机>`、`kilo2api-node-<随机>`（多节点从第 2 个起 `-2`、`-3`）；
- **本地不保存任何状态**：重复执行会列出已有 `kilo2api-gateway-*` 项目、自动接管同后缀的一组节点并更新；没有则重新随机生成；
- `-nodes N` 支持扩容；缩容时多余节点会提示，加 `-prune` 才会删除；
- 部署完成后打印网关地址、各节点地址和 `API_KEY`，直接可用。

本地也能模拟网关/节点：

```bash
# 节点
MODE=node PORT=8081 ./bin/kilo2api
# 网关（轮询 + 失败冷却 + 自动切换节点）
MODE=gateway NODES=http://127.0.0.1:8081 PORT=8080 \
NODE_STRATEGY=round_robin NODE_MAX_ATTEMPTS=3 ./bin/kilo2api
```

网关策略（全部内存态，Vercel 冷启动即重置，不持久化）：
- `round_robin`（默认）/ `random` / `fill` 三种选节点策略；
- 节点传输失败或返回 429/5xx → 进入**指数冷却**（5s→10s→20s→…，上限 60s），冷却期间跳过该节点；
- 一次请求最多尝试 `NODE_MAX_ATTEMPTS` 个不同节点，失败自动切下一个；
- 全部节点冷却时按最早恢复的兜底（fail-open），成功一次即清零失败次数。

## 接口

| 方法 | 路径 | 说明 |
| --- | --- | --- |
| POST | `/v1/chat/completions` | OpenAI Chat，支持 stream / 工具调用 / 图片输入 |
| GET | `/v1/models` | 模型列表（只含免费模型，标准格式含 context_length / architecture） |
| GET | `/health` | 状态、版本、mode、节点数 |
| GET | `/ip` | 出口 IP（Cloudflare trace） |

别名：`/chat/completions`、`/models`。

## 环境变量

| 变量 | 默认 | 说明 |
| --- | --- | --- |
| `PORT` | `8080` | 监听端口（本地 / Docker） |
| `API_KEY` | 空 | 鉴权密钥，逗号分隔多个；空表示不校验 |
| `DEBUG` | `false` | 调试日志 |
| `PROXY_URL` | 空 | 单机模式可选 HTTP 出口代理（http/https/socks5） |
| `MODE` | `standalone` | `standalone` / `node` / `gateway` |
| `NODES` | 空 | gateway 模式下的节点地址（逗号分隔） |
| `NODE_API_KEY` | 空 | gateway 访问节点用的 key |
| `NODE_STRATEGY` | `round_robin` | 节点选择：`round_robin` / `random` / `fill` |
| `NODE_MAX_ATTEMPTS` | `3` | 单次请求最多尝试几个节点（含首次） |
| `KILO2API_BASE_URL` | 官方网关 | 覆盖上游地址 |
| `KILO2API_CONNECT_TIMEOUT_MS` | `90000` | 建连 / 等响应头超时 |
| `KILO2API_TIMEOUT_MS` | `300000` | 单次请求总超时（对齐 Vercel 免费计划 5 分钟） |

设置 `API_KEY` 后，业务接口与 `/v1/models` 都需要 `Authorization: Bearer <key>`；`/health`、`/ip` 公开。


