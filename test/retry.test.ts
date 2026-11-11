import { describe, expect, it } from "vite-plus/test"

import { backoff, retryAfterMs, retryable } from "../src/retry"

describe("retry", () => {
  it("classifies statuses", () => {
    expect(retryable(429)).toBe(true)
    expect(retryable(500)).toBe(true)
    expect(retryable(503)).toBe(true)
    expect(retryable(400)).toBe(false)
    expect(retryable(401)).toBe(false)
    expect(retryable(200)).toBe(false)
  })

  it("backoff is bounded", () => {
    expect(backoff(0)).toBe(300)
    expect(backoff(1)).toBe(600)
    expect(backoff(2)).toBe(1200)
    expect(backoff(3)).toBe(2400)
    expect(backoff(9)).toBe(2400)
  })

  it("parses retry-after", () => {
    expect(retryAfterMs("3")).toBe(3000)
    expect(retryAfterMs("120")).toBe(10000)
    expect(retryAfterMs("0")).toBeNull()
    expect(retryAfterMs("soon")).toBeNull()
    expect(retryAfterMs(null)).toBeNull()
  })
})
