import { describe, expect, it } from "vite-plus/test"

import {
  FREE_MODEL,
  FREE_ROUTER_MODEL,
  Gate,
  GateError,
  isFreeId,
  resolveModelName,
} from "../src/gate"

describe("gate", () => {
  it("static free rules", () => {
    expect(isFreeId("kilo-auto/free")).toBe(true)
    expect(isFreeId("openrouter/free")).toBe(true)
    expect(isFreeId("cohere/north-mini-code:free")).toBe(true)
    expect(isFreeId("kilo-auto/balanced")).toBe(false)
    expect(isFreeId("anthropic/claude-sonnet-4.5")).toBe(false)
    expect(isFreeId("")).toBe(false)
  })

  it("aliases resolve", () => {
    expect(resolveModelName("auto", "x")).toBe(FREE_MODEL)
    expect(resolveModelName("FREE", "x")).toBe(FREE_MODEL)
    expect(resolveModelName("", "kilo-auto/free")).toBe(FREE_MODEL)
    expect(resolveModelName("openrouter/free", "")).toBe(FREE_ROUTER_MODEL)
    expect(resolveModelName("some/model", "")).toBe("some/model")
  })

  it("blocks paid and allows upstream-marked free", () => {
    const gate = new Gate(true, FREE_MODEL)
    const payload = {
      model: "anthropic/claude-sonnet-4.5",
      messages: [{ role: "user", content: "hi" }],
    }
    expect(() => gate.resolve(payload)).toThrow(GateError)
    try {
      gate.resolve(payload)
    } catch (error) {
      expect(error).toBeInstanceOf(GateError)
      expect((error as GateError).modelNotFound).toBe(true)
      expect((error as GateError).reason).toContain("requires a Kilo account token")
    }

    gate.knownFree = (model) => model === "stealth/glyph-cluster"
    expect(gate.allows("stealth/glyph-cluster")).toBe(true)
    expect(
      gate.resolve({ model: "stealth/glyph-cluster", messages: [{ role: "user", content: "hi" }] }),
    ).toBe("stealth/glyph-cluster")
    expect(gate.allows("anthropic/claude-sonnet-4.5")).toBe(false)
  })

  it("requires non-empty messages", () => {
    const gate = new Gate(true, FREE_MODEL)
    try {
      gate.resolve({ model: "auto", messages: [] })
      throw new Error("should have thrown")
    } catch (error) {
      expect(error).toBeInstanceOf(GateError)
      expect((error as GateError).modelNotFound).toBe(false)
      expect((error as GateError).reason).toBe("messages must be a non-empty array")
    }
  })
})
