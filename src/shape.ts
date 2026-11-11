// 请求整形：把客户端体改成上游能吃的形状。
// 只做四件事，其余字段一律透传：覆盖 model、补 stream_options、
// 删本地字段、清洗消息（reasoning_content → reasoning 等）。

import { asRecord } from "./util"

/** 构造发往上游的请求体（返回新对象，不修改调用方入参）。 */
export function build(payload: Record<string, unknown>, model: string): Record<string, unknown> {
  const root: Record<string, unknown> = asRecord(payload) ? structuredClone(payload) : {}
  root.model = model
  delete root.api_key
  delete root.apiKey
  delete root.metadata

  const stream = root.stream === true
  if (stream && !("stream_options" in root)) {
    root.stream_options = { include_usage: true }
  }

  if (Array.isArray(root.messages)) {
    cleanMessages(root.messages)
  }
  return root
}

/** 逐条规整消息：
 * - `reasoning_content` 改名成 `reasoning`，不丢思考内容；
 * - `reasoning` / `reasoning_details` 原样保留；
 * - `content` 缺失且没有 `tool_calls` 时补空串；
 * - `tool_calls[].function.arguments` 是对象就序列化成字符串。
 */
export function cleanMessages(messages: unknown[]): void {
  for (const message of messages) {
    const object = asRecord(message)
    if (!object) continue

    const reasoningContent = object.reasoning_content
    if (
      typeof reasoningContent === "string" &&
      !("reasoning" in object) &&
      reasoningContent !== ""
    ) {
      object.reasoning = reasoningContent
    }
    delete object.reasoning_content

    const missingContent = !("content" in object) || object.content === null
    if (missingContent && !("tool_calls" in object)) {
      object.content = ""
    }

    if (Array.isArray(object.tool_calls)) {
      for (const call of object.tool_calls) {
        const callObject = asRecord(call)
        const fn = callObject ? asRecord(callObject.function) : null
        if (!fn) continue
        if (asRecord(fn.arguments)) {
          fn.arguments = JSON.stringify(fn.arguments)
        }
      }
    }
  }
}
