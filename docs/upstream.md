# 上游事实（Kilo AI Gateway）

以下结论都是匿名 `Bearer anonymous` 直接请求 `https://ai-gateway.kilo.ai/api/v1` 得出的，
改协议层之前先对照这张表。

| 项目 | 结论 |
| --- | --- |
| 免费模型 | `kilo-auto/free`、`openrouter/free`、`*:free` 全部 200，无需账号 |
| 付费模型 | 匿名 → `401 {"error":{"code":"PAID_MODEL_AUTH_REQUIRED"}}` |
| 传输指纹 | 不校验，curl / PowerShell / Go / Rust 默认 TLS 都能过 |
| 请求头 | `HTTP-Referer: https://kilo.ai/`、`X-Title: Kilo Code`、UA `opencode-kilo-provider`；其余 `X-KILOCODE-*` 只做归因 |
| 流式 | `stream: true` 返回 SSE，帧前可能带注释行 `: KILO PROCESSING`，结尾 `data: [DONE]` |
| 响应字段 | chunk/message 除 `content` 外还有 `reasoning`、`reasoning_details`、`provider`、`cost` |
| 非流式 | 直接回完整 JSON（不是流式聚合），本地透传 + 补字段即可 |
| 模型列表 | `GET /models` 免鉴权，每条自带 `isFree` 布尔 |
| 免费判定 | 用 `isFree`，不要用价格猜：`google/lyria-*` 价格是 0 但 `isFree: false`（音乐模型） |
| `kilo-auto/free` | 真实落到哪个模型由上游路由决定（见过 `stealth/glyph-cluster`、`nvidia/nemotron-3-ultra-550b-a55b:free`），响应里的 `model` 是真实模型 |

## 客户端常量来源

官方客户端开源在 `Kilo-Org/kilocode`（MIT 客户端 + source-available 网关），关键常量在
`packages/kilo-gateway/src/api/constants.ts`：

```
DEFAULT_KILO_AI_GATEWAY_URL = https://ai-gateway.kilo.ai/api/v1
ANONYMOUS_API_KEY          = "anonymous"
DEFAULT_FREE_MODEL         = "kilo-auto/free"
USER_AGENT_BASE            = "opencode-kilo-provider"
HEADER_ORGANIZATIONID / TASKID / PROJECTID / MACHINEID / EDITORNAME / FEATURE
```

请求头在 `packages/kilo-gateway/src/headers.ts` 组装，`HTTP-Referer` / `X-Title` 在
`packages/core/src/plugin/provider/kilo.ts` 注入。
