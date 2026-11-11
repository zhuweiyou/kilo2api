// SSE 处理：逐帧转发时把 `reasoning` 镜像成 `reasoning_content`，
// 以及把上游流聚合成非流式对象。按字节处理，跨 chunk 边界安全。

import { asRecord } from "./util"

const encoder = new TextEncoder()
const decoder = new TextDecoder()

function concat(chunks: Uint8Array[]): Uint8Array {
  if (chunks.length === 0) return new Uint8Array(0)
  if (chunks.length === 1) return chunks[0]!
  let total = 0
  for (const chunk of chunks) total += chunk.length
  const out = new Uint8Array(total)
  let offset = 0
  for (const chunk of chunks) {
    out.set(chunk, offset)
    offset += chunk.length
  }
  return out
}

/** 流式帧改写器：保留未完成的半帧，跨 chunk 边界安全。 */
export class SseMirror {
  private buffer = new Uint8Array(0)
  private done = false

  isDone(): boolean {
    return this.done
  }

  /** 送入一段上游字节，返回应写给客户端的字节。 */
  push(chunk: Uint8Array): Uint8Array {
    if (this.done) return new Uint8Array(0)
    const merged = new Uint8Array(this.buffer.length + chunk.length)
    merged.set(this.buffer, 0)
    merged.set(chunk, this.buffer.length)
    this.buffer = merged

    const out: Uint8Array[] = []
    let newline = this.buffer.indexOf(0x0a)
    while (newline !== -1) {
      const line = this.buffer.slice(0, newline + 1)
      this.buffer = this.buffer.slice(newline + 1)
      this.handleLine(line, out)
      if (this.done) break
      newline = this.buffer.indexOf(0x0a)
    }
    return concat(out)
  }

  /** 结束流：把没有换行结尾的残余行补出去。 */
  finish(): Uint8Array {
    const out: Uint8Array[] = []
    if (!this.done && this.buffer.length > 0) {
      const line = this.buffer
      this.buffer = new Uint8Array(0)
      this.handleLine(line, out)
    }
    return concat(out)
  }

  private handleLine(line: Uint8Array, out: Uint8Array[]): void {
    const text = decoder.decode(line)
    const trimmed = text.replace(/[\r\n]+$/, "")
    if (trimmed.startsWith("data:")) {
      const payload = trimmed.slice(5).trim()
      if (payload.length === 0) return
      if (payload === "[DONE]") {
        out.push(encoder.encode("data: [DONE]\n\n"))
        this.done = true
        return
      }
      const rewritten = mirrorPayload(payload)
      out.push(encoder.encode(`data: ${rewritten ?? payload}\n\n`))
    } else if (trimmed.length === 0) {
      // 上游的帧分隔空行；我们自己补 \n\n，这里忽略。
    } else {
      // 注释行（`: KILO PROCESSING`）等原样透传，保持上游节奏。
      out.push(encoder.encode(`${trimmed}\n`))
    }
  }
}

/** 给单帧的每个 delta 补 `reasoning_content`；没有改动返回 `null`。 */
export function mirrorPayload(payload: string): string | null {
  let value: unknown
  try {
    value = JSON.parse(payload)
  } catch {
    return null
  }
  if (!mirrorValue(value)) return null
  return JSON.stringify(value)
}

function mirrorValue(value: unknown): boolean {
  const root = asRecord(value)
  if (!root) return false
  const choices = root.choices
  if (!Array.isArray(choices)) return false
  let changed = false
  for (const choice of choices) {
    const choiceObject = asRecord(choice)
    if (!choiceObject) continue
    const delta = asRecord(choiceObject.delta)
    if (!delta) continue
    const reasoning = delta.reasoning
    if (typeof reasoning !== "string" || reasoning === "") continue
    if ("reasoning_content" in delta) continue
    delta.reasoning_content = reasoning
    changed = true
  }
  return changed
}

class CallAccum {
  id = ""
  name = ""
  arguments = ""
}

/** 把 SSE 帧聚合成一个非流式响应对象。 */
export class SseCollector {
  private id: string | null = null
  private model: string | null = null
  private created = 0
  private content = ""
  private reasoning = ""
  private finish: string | null = null
  private usage: unknown = null
  private readonly calls = new Map<number, CallAccum>()

  /** 送入完整 SSE 文本（非流式兜底用）。 */
  feedText(text: string): void {
    for (const line of text.split("\n")) {
      if (!line.startsWith("data:")) continue
      const payload = line.slice(5).trim()
      if (payload.length === 0) continue
      this.push(payload)
    }
  }

  /** 送入一帧的 payload（不含 `data:` 前缀）。 */
  push(payload: string): void {
    if (payload === "[DONE]") return
    let value: unknown
    try {
      value = JSON.parse(payload)
    } catch {
      return
    }
    const root = asRecord(value)
    if (!root) return

    if (this.id === null && typeof root.id === "string") this.id = root.id
    if (this.model === null && typeof root.model === "string") this.model = root.model
    if (this.created === 0 && typeof root.created === "number") this.created = root.created
    if (root.usage !== undefined && root.usage !== null) this.usage = root.usage

    const choices = root.choices
    if (!Array.isArray(choices)) return
    for (const choice of choices) {
      const choiceObject = asRecord(choice)
      if (!choiceObject) continue
      if (typeof choiceObject.finish_reason === "string" && choiceObject.finish_reason !== "") {
        this.finish = choiceObject.finish_reason
      }
      const delta = asRecord(choiceObject.delta)
      if (!delta) continue
      if (typeof delta.content === "string") this.content += delta.content
      for (const key of ["reasoning", "reasoning_content"] as const) {
        const text = delta[key]
        if (typeof text === "string") this.reasoning += text
      }

      const calls = delta.tool_calls
      if (!Array.isArray(calls)) continue
      for (const call of calls) {
        const callObject = asRecord(call)
        if (!callObject) continue
        const index = typeof callObject.index === "number" ? callObject.index : 0
        let entry = this.calls.get(index)
        if (!entry) {
          entry = new CallAccum()
          this.calls.set(index, entry)
        }
        if (entry.id === "" && typeof callObject.id === "string") entry.id = callObject.id
        const fn = asRecord(callObject.function)
        if (!fn) continue
        if (entry.name === "" && typeof fn.name === "string") entry.name = fn.name
        if (typeof fn.arguments === "string") entry.arguments += fn.arguments
      }
    }
  }

  intoValue(): Record<string, unknown> {
    const message: Record<string, unknown> = { role: "assistant", content: this.content }
    if (this.reasoning !== "") message.reasoning_content = this.reasoning
    if (this.calls.size > 0) {
      message.tool_calls = [...this.calls.entries()]
        .sort((left, right) => left[0] - right[0])
        .map(([, call]) => ({
          id: call.id,
          type: "function",
          function: { name: call.name, arguments: call.arguments },
        }))
    }

    let finish = this.finish
    if (finish === null) finish = "tool_calls" in message ? "tool_calls" : "stop"

    const result: Record<string, unknown> = {
      id: this.id ?? "chatcmpl-kilo2api",
      object: "chat.completion",
      created: Math.max(this.created, 0),
      model: this.model ?? "",
      choices: [{ index: 0, message, finish_reason: finish }],
    }
    if (this.usage !== null) result.usage = this.usage
    return result
  }
}

/** 给非流式响应补 `message.reasoning_content`；没有改动则原样返回。 */
export function decorateJson(raw: string): string {
  let value: unknown
  try {
    value = JSON.parse(raw)
  } catch {
    return raw
  }
  let changed = false
  const root = asRecord(value)
  const choices = root?.choices
  if (root && Array.isArray(choices)) {
    for (const choice of choices) {
      const choiceObject = asRecord(choice)
      if (!choiceObject) continue
      const message = asRecord(choiceObject.message)
      if (!message) continue
      const reasoning = message.reasoning
      if (typeof reasoning !== "string" || reasoning === "") continue
      if ("reasoning_content" in message) continue
      message.reasoning_content = reasoning
      changed = true
    }
  }
  return changed ? JSON.stringify(value) : raw
}
