// 运行配置：对外只有少量环境变量，其余全是内置常量。
// 关键常量：网关地址、默认免费模型、匿名 token、官方 UA。

/** Kilo AI Gateway 的 OpenAI 兼容入口（官方客户端同款）。 */
export const DEFAULT_GATEWAY_BASE_URL = "https://ai-gateway.kilo.ai/api/v1"
/** 官方客户端未登录时的默认模型。 */
export const DEFAULT_MODEL = "kilo-auto/free"
/** 未登录时发给上游的 Bearer 值。 */
export const ANONYMOUS_TOKEN = "anonymous"
/** 与官方客户端一致的 UA。 */
export const DEFAULT_USER_AGENT = "opencode-kilo-provider/7.0.0"
/** 对应 `X-KILOCODE-EDITORNAME`。 */
export const DEFAULT_EDITOR_NAME = "Kilo CLI 7.0.0"

/** 建连 + 等响应头的超时（毫秒）。 */
export const CONNECT_TIMEOUT_MS = 90_000
/** 429/5xx 的最大尝试次数（含首次）。 */
export const MAX_ATTEMPTS = 3
/** 模型列表缓存时长（毫秒）。 */
export const MODEL_CACHE_TTL_MS = 600_000
/** 只走匿名免费通道。 */
export const FREE_ONLY = true

export const CHAT_PATH = "/chat/completions"
export const MODELS_PATH = "/models"

export const DEFAULT_PORT = 8080
/** 请求体上限。 */
export const MAX_BODY_BYTES = 32 << 20

/** 环境变量来源。Workers 用 `c.env`，其余运行时回落到 `process.env`。 */
export type EnvSource = Record<string, string | undefined>

function processEnv(): EnvSource {
  const scope = globalThis as { process?: { env?: Record<string, string | undefined> } }
  return scope.process?.env ?? {}
}

// Vercel Edge 只会内联「静态引用」的 process.env.XXX（动态下标访问拿不到）。
// 这里对每个变量做一次静态读取，Node / Edge 都能取到值。
function staticEnv(): EnvSource {
  if (typeof process === "undefined" || !process.env) return {}
  return {
    API_KEY: process.env.API_KEY,
    DEBUG: process.env.DEBUG,
    PORT: process.env.PORT,
    PROXY_URL: process.env.PROXY_URL,
    KILO2API_BASE_URL: process.env.KILO2API_BASE_URL,
    KILO2API_VERSION: process.env.KILO2API_VERSION,
  }
}

export function splitKeys(raw?: string): string[] {
  if (!raw) return []
  return raw
    .split(",")
    .map((value) => value.trim())
    .filter((value) => value.length > 0)
}

/** 校验 PROXY_URL；非法协议直接抛错（由各端入口在启动时调用）。 */
export function validateProxyUrl(raw: string): string {
  const trimmed = raw.trim()
  const separator = trimmed.indexOf("://")
  if (separator <= 0) {
    throw new Error(`PROXY_URL 缺少协议前缀: ${JSON.stringify(raw)}`)
  }
  const scheme = trimmed.slice(0, separator).toLowerCase()
  if (!["http", "https", "socks5", "socks5h"].includes(scheme)) {
    throw new Error(`PROXY_URL 只支持 http/https/socks5，当前协议为 ${JSON.stringify(scheme)}`)
  }
  const rest = trimmed.slice(separator + 3).replace(/^\/+|\/+$/g, "")
  if (rest.length === 0) {
    throw new Error(`PROXY_URL 缺少 host: ${JSON.stringify(raw)}`)
  }
  return trimmed
}

export interface ConfigOptions {
  apiKeys?: string[]
  debug?: boolean
  port?: number
  proxyUrl?: string | null
  baseUrl?: string
  version?: string
}

/** 启动时定下来的配置快照。 */
export class Config {
  readonly apiKeys: string[]
  readonly debug: boolean
  readonly port: number
  readonly proxyUrl: string | null
  readonly baseUrl: string
  readonly version: string

  constructor(options: ConfigOptions = {}) {
    this.apiKeys = options.apiKeys ?? []
    this.debug = options.debug ?? false
    this.port = typeof options.port === "number" && options.port > 0 ? options.port : DEFAULT_PORT
    this.proxyUrl = options.proxyUrl ?? null
    this.baseUrl = options.baseUrl?.trim() || DEFAULT_GATEWAY_BASE_URL
    this.version = options.version?.trim() || "dev"
  }

  /** 从环境变量读取；`env` 优先于 `process.env`，`overrides` 再覆盖。 */
  static fromEnv(env: EnvSource = {}, overrides: ConfigOptions = {}): Config {
    const fixed = staticEnv()
    const dynamic = processEnv()
    const read = (key: string): string | undefined => env[key] ?? fixed[key] ?? dynamic[key]

    const rawProxy = (read("PROXY_URL") ?? "").trim()
    const rawPort = Number.parseInt((read("PORT") ?? "").trim(), 10)
    const port = Number.isFinite(rawPort) && rawPort > 0 ? rawPort : DEFAULT_PORT

    return new Config({
      apiKeys: overrides.apiKeys ?? splitKeys(read("API_KEY")),
      debug: overrides.debug ?? read("DEBUG") === "true",
      port: overrides.port ?? port,
      proxyUrl: overrides.proxyUrl !== undefined ? overrides.proxyUrl : rawProxy || null,
      baseUrl: overrides.baseUrl ?? read("KILO2API_BASE_URL"),
      version: overrides.version ?? read("KILO2API_VERSION"),
    })
  }

  /** `Authorization` / `X-API-Key` 的 token 是否命中任一密钥。 */
  authorized(token: string): boolean {
    if (this.apiKeys.length === 0) return true
    const trimmed = token.trim()
    return this.apiKeys.includes(trimmed)
  }
}
