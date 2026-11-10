# kilo2api

把 [Kilo AI Gateway](https://kilo.ai/docs/gateway) 变成 OpenAI 兼容 API 的代理。
四种部署方式，挑一个用。

## 方式一：Docker

```bash
docker run -d --name kilo2api -p 8080:8080 \
  -e API_KEY=sk-local-123 \
  ghcr.io/zhuweiyou/kilo2api:latest
```

支持 `linux/amd64` 与 `linux/arm64`，直接用 `latest`。

```bash
curl http://127.0.0.1:8080/health
```

## 方式二：Vercel

构建期直接使用 Release 里的 addon。

1. 把仓库导入 Vercel（Git 集成，`VERCEL_GIT_REPO_OWNER/SLUG` 会自动注入）；
2. 配置环境变量 `API_KEY`（你自己定的本地密钥）；
   - 如果不是用 Git 集成导入，额外设 `KILO2API_RELEASE_REPO`（默认 `zhuweiyou/kilo2api`）；
   - 想钉住某个版本时设 `KILO2API_VERSION=v0.1.0`（默认 `latest`）；
3. Deploy。`scripts/fetch_node.sh` 会把 `kilo2api.linux-x64-gnu.node` 下载到 `bin/`，函数里直接 `require`。

部署完把客户端 `base_url` 指到部署域名加 `/v1` 即可。

## 方式三：Cloudflare Worker

```bash
curl -LO https://github.com/zhuweiyou/kilo2api/releases/latest/download/kilo2api.zip
unzip kilo2api.zip -d kilo2api && cd kilo2api
npx wrangler secret put API_KEY
npx wrangler deploy
```

部署完成后 Cloudflare 会输出 `kilo2api.*.workers.dev` 形式的地址。
Worker 侧不支持 `PROXY_URL`（边缘没有任意拨号），其余行为与 Docker 版一致。

## 方式四：直接跑二进制

从 Releases 下载 `kilo2api_linux_amd64` 或 `kilo2api_linux_arm64`：

```bash
chmod +x kilo2api_linux_amd64
API_KEY=sk-local-123 PORT=8080 ./kilo2api_linux_amd64
```

## 客户端接入

- `base_url`：`http://127.0.0.1:8080/v1`（Vercel / Worker 换成你的域名）
- `api_key`：`API_KEY` 的值（没设就不校验）
- `model`：`auto`（等于 `kilo-auto/free`）或 `/v1/models` 里的任意免费模型

```bash
curl -N http://127.0.0.1:8080/v1/chat/completions \
  -H "Authorization: Bearer sk-local-123" \
  -H "Content-Type: application/json" \
  -d '{"model":"auto","stream":true,"messages":[{"role":"user","content":"你好"}]}'
```

## 接口

| 方法 | 路径 | 说明 |
| --- | --- | --- |
| POST | `/v1/chat/completions` | 对话，支持 `stream`、工具调用、图片输入 |
| GET | `/v1/models` | 模型列表，只含免费模型 |
| GET | `/health` | 状态、版本 |
| GET | `/ip` | 出口 IP（Docker 版）；Worker 返回边缘位置信息 |

兼容别名：`/chat/completions`、`/models`。

## 环境变量

| 变量 | 默认 | 说明 |
| --- | --- | --- |
| `PORT` | `8080` | 监听端口（仅 Docker / 二进制） |
| `API_KEY` | 空 | 本地鉴权密钥，逗号分隔多个，空表示不校验 |
| `DEBUG` | `false` | 调试日志 |
| `PROXY_URL` | 空 | 上游出口：`http://`、`https://`、`socks5://`（Worker 忽略） |

## 文档

- [docs/build.md](docs/build.md)：三种产物的构建与发布形态
- [docs/architecture.md](docs/architecture.md)：闸门、整形、SSE、重试的实现
- [docs/upstream.md](docs/upstream.md)：上游实测结论与官方客户端常量
- [AGENTS.md](AGENTS.md)：开发约定与测试矩阵
