// 模型闸门：别名归一化 + 免费/付费判断。静态规则之外还要问上游 `isFree`，
// 因为像 `stealth/glyph-cluster` 这类模型名字里没有 `:free` 后缀但确实免费。

export const FREE_MODEL = "kilo-auto/free"
export const FREE_ROUTER_MODEL = "openrouter/free"

/** 静态免费规则。 */
export function isFreeId(model: string): boolean {
  const id = model.trim().toLowerCase()
  return id.length > 0 && (id === FREE_MODEL || id === FREE_ROUTER_MODEL || id.endsWith(":free"))
}

/** 常见别名 → 免费自动路由。 */
export function alias(model: string): string | null {
  switch (model.trim().toLowerCase()) {
    case "auto":
    case "free":
    case "kilo":
    case "kilo-auto":
    case "kilo-code":
    case "default":
    case "kilo/default":
      return FREE_MODEL
    default:
      return null
  }
}

/** 归一化模型名：空值用默认模型，别名映射到免费通道。 */
export function resolveModelName(model: unknown, fallback: string): string {
  const raw = typeof model === "string" && model.trim() !== "" ? model.trim() : fallback
  return alias(raw) ?? raw
}

/** 闸门拒绝的原因；`modelNotFound` 决定 HTTP 回 404 还是 400。 */
export class GateError extends Error {
  readonly model: string
  readonly reason: string
  readonly modelNotFound: boolean

  constructor(model: string, reason: string, modelNotFound: boolean) {
    super(reason)
    this.name = "GateError"
    this.model = model
    this.reason = reason
    this.modelNotFound = modelNotFound
  }
}

export type FreeCheck = (model: string) => boolean

export class Gate {
  readonly freeOnly: boolean
  readonly defaultModel: string
  /** 查上游 `isFree`（带缓存）；未设置时只按静态规则判断。 */
  knownFree?: FreeCheck

  constructor(freeOnly: boolean, defaultModel: string) {
    this.freeOnly = freeOnly
    this.defaultModel = defaultModel
  }

  /** 静态规则优先，其次问上游标记。 */
  allows(model: string): boolean {
    if (isFreeId(model)) return true
    return this.knownFree ? this.knownFree(model) : false
  }

  /** 解析并校验请求里的模型；`GateError` 带拒绝原因与 404/400 语义。 */
  resolve(payload: Record<string, unknown>): string {
    const model = resolveModelName(payload.model, this.defaultModel)
    if (this.freeOnly && !this.allows(model)) {
      throw new GateError(
        model,
        `model ${JSON.stringify(model)} requires a Kilo account token (this proxy only serves the anonymous free tier: ${FREE_MODEL}, ${FREE_ROUTER_MODEL}, *:free and anything the gateway marks isFree)`,
        true,
      )
    }
    const messages = payload.messages
    const hasMessages = Array.isArray(messages) && messages.length > 0
    if (!hasMessages) {
      throw new GateError(model, "messages must be a non-empty array", false)
    }
    return model
  }
}
