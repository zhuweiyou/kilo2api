// 重试策略：只有 429/5xx 值得重试，`Retry-After` 优先，上限 10 秒。

export function retryable(status: number): boolean {
  return status === 429 || status === 500 || status === 502 || status === 503 || status === 504
}

/** 指数退避 300 / 600 / 1200 / 2400ms。 */
export function backoff(attempt: number): number {
  const millis = 300 * 2 ** Math.min(attempt, 3)
  return Math.min(millis, 2400)
}

/** 解析 `Retry-After`（只认秒数），返回毫秒，上限 10 秒。 */
export function retryAfterMs(value: string | null | undefined): number | null {
  if (!value) return null
  const seconds = Number.parseInt(value.trim(), 10)
  if (!Number.isFinite(seconds) || seconds <= 0) return null
  return Math.min(seconds, 10) * 1000
}

export function sleep(milliseconds: number): Promise<void> {
  return new Promise((resolve) => setTimeout(resolve, milliseconds))
}
