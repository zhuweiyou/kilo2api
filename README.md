# kilo2api

把 [Kilo AI Gateway](https://kilo.ai/docs/gateway) 变成 OpenAI 兼容 API 的代理。
用 **Hono + TypeScript** 实现，一套代码同时跑在 **Node / Bun / Deno / Cloudflare Workers / Vercel**，
不需要交叉编译。

> Vite+（`vp` / `vpx`）只用于**开发与构建**。构建产物是纯 JavaScript，部署阶段只需要运行时本身，
> 不安装 vite-plus，也不做任何原生编译。

## 目录结构

```
src/
  config.ts      配置常量 + 环境变量
  gate.ts        模型闸门（别名 / 免费规则）
  shape.ts       请求整形（reasoning_content → reasoning 等）
  sse.ts         SSE 镜像 + 聚合
  model.ts       模型列表解析
  retry.ts       429/5xx 重试
  error.ts       OpenAI 风格错误体
  upstream.ts    上游编排（全局 fetch，重试）
  catalog.ts     模型列表缓存（TTL）
  app.ts         Hono 应用（路由 / 鉴权 / 流式）
  index.ts       默认 app + createApp + 核心导出
  entries/
    node.ts      @hono/node-server（支持 PROXY_URL）
    bun.ts       Bun.serve
    deno.ts      Deno.serve
    cloudflare.ts Cloudflare Workers
    vercel.ts    Vercel Edge Functions
test/            单元测试 + 假上游集成测试（Vitest）
api/index.js     Vercel 函数入口（直接引用 dist 产物）
```

## 快速开始（Node）

```bash
pnpm install
pnpm dev            # vpx 直接跑 TypeScript，无需编译
# 或先构建再跑产物
pnpm build          # vp pack → dist/entries/node.mjs
pnpm start          # node dist/entries/node.mjs
```

```bash
curl http://127.0.0.1:8080/health
```

## 多端运行

| 端                 | 命令 / 入口                                                | 说明                                                  |
| ------------------ | ---------------------------------------------------------- | ----------------------------------------------------- |
| Node               | `pnpm dev` / `node dist/entries/node.mjs`                  | 原生 `fetch`，支持 `PROXY_URL`（undici ProxyAgent）   |
| Bun                | `bun dist/entries/bun.mjs` 或 `bun run src/entries/bun.ts` | 默认导出 `{ port, fetch }`                            |
| Deno               | `deno run --allow-net --allow-env dist/entries/deno.mjs`   | `Deno.serve`                                          |
| Cloudflare Workers | `wrangler dev` / `wrangler deploy`                         | `main = src/entries/cloudflare.ts`，wrangler 自行打包 |
| Vercel             | 导入仓库，`api/index.js` + `vercel.json`                   | Edge Function，引用 `dist` 产物                       |

Docker（多阶段，部署层不含 vite-plus；Dockerfile 在 `docker/` 下，构建上下文是仓库根目录）：

```bash
# 直接构建（-f 指定 Dockerfile，最后的 . 是仓库根目录）
docker build -f docker/Dockerfile -t kilo2api:local .

# 或用 compose（自带构建上下文与端口映射）
docker compose -f docker/docker-compose.yml up -d --build

docker run -d --name kilo2api -p 8080:8080 -e API_KEY=sk-local-123 kilo2api:local
```

## 接口

| 方法 | 路径                   | 说明                                    |
| ---- | ---------------------- | --------------------------------------- |
| POST | `/v1/chat/completions` | 对话，支持 `stream`、工具调用、图片输入 |
| GET  | `/v1/models`           | 模型列表，只含免费模型                  |
| GET  | `/health`              | 状态、版本                              |
| GET  | `/ip`                  | 出口 IP（多个供应商并发查询，各端一致） |

兼容别名：`/chat/completions`、`/models`。

## 环境变量

| 变量                | 默认     | 说明                                          |
| ------------------- | -------- | --------------------------------------------- |
| `PORT`              | `8080`   | 监听端口（Node/Bun/Deno）                     |
| `API_KEY`           | 空       | 鉴权密钥，逗号分隔多个；空表示不校验          |
| `DEBUG`             | `false`  | 调试日志                                      |
| `PROXY_URL`         | 空       | 上游出口：`http/https/socks5`（仅 Node 生效） |
| `KILO2API_BASE_URL` | 官方网关 | 覆盖上游地址（自建镜像 / 测试）               |

配置方式（设置 `API_KEY` 后，`/v1/chat/completions` 和 `/v1/models` 都需要带 `Authorization: Bearer <key>`；`/health`、`/ip` 始终公开）：

```bash
# Node / 二进制
API_KEY=sk-xxx PORT=8080 node dist/entries/node.mjs

# Docker
docker run -p 8080:8080 -e API_KEY=sk-xxx kilo2api:local

# Cloudflare Workers（Secret，立即生效）
wrangler secret put API_KEY

# Vercel（Production 环境变量，加完后重新部署）
vercel env add API_KEY production --value "sk-xxx" --yes
vercel deploy --prod --yes
```

## 开发与检查

```bash
pnpm check          # vp check：oxlint + oxfmt + 类型检查
pnpm test           # vp test：Vitest（单元 + 假上游集成）
```

## 行为说明

- 模型闸门：静态免费规则（`kilo-auto/free`、`openrouter/free`、`*:free`）+ 上游 `isFree` 刷新；
- 请求整形：`reasoning_content` 改名 `reasoning`、补 `stream_options`、清洗工具调用参数；
- SSE：逐帧把 `reasoning` 镜像成 `reasoning_content`，非流式时聚合上游流；
- 重试：仅 429/5xx，`Retry-After` 优先，最多 3 次；
- 错误：统一翻成 OpenAI 风格错误体，`/v1/models` 只列出免费模型。

## CI / 发布

- `.github/workflows/ci.yml`：push `main` / PR / 手动 → 跑 `vp check`、`vp test`、`vp build`，**不构建也不发布镜像**。
- `.github/workflows/publish-image.yml`：push `main` 与推送 `v*` tag 都构建 **amd64 + arm64 双架构**（不用 QEMU：两个架构各自在原生 runner 构建、按 digest 推送，最后合并 manifest；main 推 `latest` + `sha-<sha>`，tag 推版本 tag）；不监听 PR，别人的 PR 只跑 CI。
- `.github/workflows/release.yml`：手动填表选 `patch/minor/major` → 自动推算版本 → 构建产物（`kilo2api-dist-<ver>.tar.gz`、`kilo2api-src-<ver>.tar.gz`、`SHA256SUMS`）→ 打 tag → 建 GitHub Release → 触发镜像发布。

镜像地址：`ghcr.io/zhuweiyou/kilo2api`（`latest` 跟 `main`，版本 tag 跟 Release）。
