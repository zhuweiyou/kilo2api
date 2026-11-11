import { describe, expect, it } from "vite-plus/test"

import { parseModels } from "../src/model"

describe("model", () => {
  it("parses and prefers isFree", () => {
    const body = JSON.stringify({
      data: [
        { id: "kilo-auto/free", name: "Auto Free", created: 1, isFree: true },
        { id: "stealth/glyph-cluster", isFree: true },
        {
          id: "google/lyria-3-pro-preview",
          isFree: false,
          pricing: { prompt: "0", completion: "0" },
        },
        {
          id: "anthropic/claude-sonnet-4.5",
          pricing: { prompt: "0.000003", completion: "0.000015" },
        },
        { id: "cohere/north-mini-code:free" },
      ],
    })
    const models = parseModels(body)
    expect(models.length).toBe(5)
    expect(models[0]!.free).toBe(true)
    expect(models[1]!.free).toBe(true)
    expect(models[2]!.free).toBe(false)
    expect(models[3]!.free).toBe(false)
    expect(models[4]!.free).toBe(true)
    expect(models[0]!.name).toBe("Auto Free")
    expect(models[0]!.created).toBe(1)
  })

  it("handles empty or broken lists", () => {
    expect(parseModels('{"data":[]}').length).toBe(0)
    expect(parseModels("{}").length).toBe(0)
    expect(() => parseModels("not json")).toThrow()
  })
})
