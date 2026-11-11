import { describe, expect, it } from "vite-plus/test"

import { build } from "../src/shape"

describe("shape", () => {
  it("adds model and stream_options without mutating caller", () => {
    const payload = {
      model: "ignored",
      stream: true,
      messages: [{ role: "user", content: "hi" }],
    }
    const value = build(payload, "kilo-auto/free")
    expect(value.model).toBe("kilo-auto/free")
    expect((value.stream_options as Record<string, unknown>).include_usage).toBe(true)
    expect("stream_options" in payload).toBe(false)
  })

  it("renames reasoning and keeps details", () => {
    const payload = {
      messages: [
        { role: "user", content: "hi" },
        {
          role: "assistant",
          content: "ok",
          reasoning: "upstream",
          reasoning_content: "client mirror",
          reasoning_details: [{ type: "reasoning.text", text: "detail", index: 0 }],
        },
        { role: "assistant", reasoning_content: "keep me" },
      ],
    }
    const messages = build(payload, "kilo-auto/free").messages as Array<Record<string, unknown>>
    const third = messages[1]!
    expect(third.reasoning).toBe("upstream")
    expect("reasoning_content" in third).toBe(false)
    expect(Array.isArray(third.reasoning_details)).toBe(true)

    const fourth = messages[2]!
    expect(fourth.reasoning).toBe("keep me")
    expect(fourth.content).toBe("")
  })

  it("stringifies object arguments", () => {
    const payload = {
      messages: [
        {
          role: "assistant",
          tool_calls: [
            { id: "call_1", type: "function", function: { name: "run", arguments: { cmd: "ls" } } },
          ],
        },
      ],
    }
    const messages = build(payload, "kilo-auto/free").messages as Array<Record<string, unknown>>
    const calls = messages[0]!.tool_calls as Array<Record<string, Record<string, unknown>>>
    expect(calls[0]!.function!.arguments).toBe('{"cmd":"ls"}')
  })

  it("strips local fields and keeps tools", () => {
    const payload = {
      api_key: "x",
      metadata: { a: 1 },
      messages: [{ role: "user", content: "hi" }],
      tools: [{ type: "function", function: { name: "run", parameters: { type: "object" } } }],
    }
    const value = build(payload, "kilo-auto/free")
    expect("api_key" in value).toBe(false)
    expect("metadata" in value).toBe(false)
    expect((value.tools as unknown[]).length).toBe(1)
  })
})
