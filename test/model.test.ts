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
        {
          id: "nvidia/nemotron-3.5-super-vl:free",
          isFree: true,
          context_length: 1_000_000,
          architecture: {
            input_modalities: ["text", "image", "video"],
            output_modalities: ["text"],
          },
          top_provider: { context_length: 1_000_000, max_completion_tokens: 131_072 },
          supported_parameters: ["tools", "max_tokens"],
        },
      ],
    })
    const models = parseModels(body)
    expect(models.length).toBe(6)
    expect(models[0]!.free).toBe(true)
    expect(models[1]!.free).toBe(true)
    expect(models[2]!.free).toBe(false)
    expect(models[3]!.free).toBe(false)
    expect(models[4]!.free).toBe(true)
    expect(models[0]!.name).toBe("Auto Free")
    expect(models[0]!.created).toBe(1)
    expect(models[5]!.contextLength).toBe(1_000_000)
    expect(models[5]!.maxCompletionTokens).toBe(131_072)
    expect(models[5]!.inputModalities).toContain("image")
    expect(models[5]!.supportedParameters).toContain("tools")
  })

  it("handles empty or broken lists", () => {
    expect(parseModels('{"data":[]}').length).toBe(0)
    expect(parseModels("{}").length).toBe(0)
    expect(() => parseModels("not json")).toThrow()
  })
})
