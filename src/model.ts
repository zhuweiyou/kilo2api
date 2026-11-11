// 上游模型列表解析与免费判定。上游每条自带 `isFree`，优先用它；
// 没有该字段才退回“静态规则 / 价格全 0”。同时保留标准的上下文/模态字段。

import { isFreeId } from "./gate"
import { asNumber, asRecord } from "./util"

export interface ModelInfo {
  id: string
  name?: string
  created: number
  free: boolean
  contextLength?: number
  maxCompletionTokens?: number
  inputModalities: string[]
  outputModalities: string[]
  supportedParameters: string[]
}

export function parseModels(body: string): ModelInfo[] {
  const value: unknown = JSON.parse(body)
  const root = asRecord(value)
  const data = root && Array.isArray(root.data) ? root.data : []
  const models: ModelInfo[] = []
  for (const entry of data) {
    const item = asRecord(entry)
    if (!item) continue
    const id = item.id
    if (typeof id !== "string") continue

    const architecture = asRecord(item.architecture)
    const topProvider = asRecord(item.top_provider)

    models.push({
      id,
      name: typeof item.name === "string" ? item.name : undefined,
      created: asNumber(item.created) ?? 0,
      free: isFreeEntry(id, item),
      contextLength: asNumber(item.context_length) ?? asNumber(topProvider?.context_length),
      maxCompletionTokens: asNumber(topProvider?.max_completion_tokens),
      inputModalities: stringArray(architecture?.input_modalities),
      outputModalities: stringArray(architecture?.output_modalities),
      supportedParameters: stringArray(item.supported_parameters),
    })
  }
  return models
}

function stringArray(value: unknown): string[] {
  return Array.isArray(value)
    ? value.filter((item): item is string => typeof item === "string")
    : []
}

function isFreeEntry(id: string, item: Record<string, unknown>): boolean {
  if (typeof item.isFree === "boolean") return item.isFree
  if (isFreeId(id)) return true
  const pricing = asRecord(item.pricing)
  if (!pricing) return false
  return isZero(pricing.prompt) && isZero(pricing.completion)
}

function isZero(value: unknown): boolean {
  if (value === undefined || value === null) return true
  if (typeof value === "number") return value === 0
  if (typeof value === "string") {
    const parsed = Number.parseFloat(value.trim())
    return Number.isFinite(parsed) && parsed === 0
  }
  return false
}
