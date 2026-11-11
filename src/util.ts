// 通用小工具：JSON 取值、随机 id、错误信息。
// 只依赖 Web 标准（crypto），因此 Node / Bun / Deno / Workers 都能用。

export function asRecord(value: unknown): Record<string, unknown> | null {
  return value !== null && typeof value === "object" && !Array.isArray(value)
    ? (value as Record<string, unknown>)
    : null
}

export function asString(value: unknown): string | undefined {
  return typeof value === "string" ? value : undefined
}

export function asNumber(value: unknown): number | undefined {
  return typeof value === "number" && Number.isFinite(value) ? value : undefined
}

export function errorMessage(error: unknown): string {
  if (error instanceof Error) return error.message
  return String(error)
}

function randomBytes(length: number): Uint8Array {
  const bytes = new Uint8Array(length)
  globalThis.crypto.getRandomValues(bytes)
  return bytes
}

/** 随机 hex 字符串，长度 = bytes * 2。 */
export function randomHex(bytes: number): string {
  let out = ""
  for (const byte of randomBytes(bytes)) out += byte.toString(16).padStart(2, "0")
  return out
}

/** v4 形状的 uuid（与官方客户端 task id 形态一致）。 */
export function uuidV4(): string {
  const crypto = globalThis.crypto as Crypto | undefined
  if (crypto && typeof crypto.randomUUID === "function") {
    return crypto.randomUUID()
  }
  const bytes = randomBytes(16)
  bytes[6] = (bytes[6]! & 0x0f) | 0x40
  bytes[8] = (bytes[8]! & 0x3f) | 0x80
  const hex = [...bytes].map((byte) => byte.toString(16).padStart(2, "0")).join("")
  return `${hex.slice(0, 8)}-${hex.slice(8, 12)}-${hex.slice(12, 16)}-${hex.slice(16, 20)}-${hex.slice(20)}`
}

let cachedMachineId: string | null = null

/** 进程/实例级的机器 id（`X-KILOCODE-MACHINEID`）。 */
export function machineId(): string {
  if (cachedMachineId === null) cachedMachineId = randomHex(16)
  return cachedMachineId
}
