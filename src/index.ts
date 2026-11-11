// 对外入口：默认 app（各端直接 import），以及可注入配置的 createApp 与核心工具。

import { createApp } from "./app"

export { createApp } from "./app"
export type { CreateAppOptions } from "./app"
export { Config, DEFAULT_MODEL, FREE_ONLY, type ConfigOptions } from "./config"
export { Gate, GateError, isFreeId, resolveModelName } from "./gate"
export { Upstream, UpstreamError } from "./upstream"
export { SseCollector, SseMirror, decorateJson } from "./sse"
export { parseModels, type ModelInfo } from "./model"
export { localError, transportErrorBody, upstreamErrorBody } from "./error"

/** 默认应用实例：各端入口直接复用。 */
export const app = createApp()

// Vercel 的 Hono 预设以 src/index.ts 的默认导出作为入口，自动按原路径路由（包括 `/`）。
export default app
