// 上游模型列表解析与免费判定。上游每条自带 `isFree`，优先用它；
// 没有该字段才退回“静态规则 / 价格全 0”。

import { isFreeId } from './gate'
import { asRecord } from './util'

export interface ModelInfo {
  id: string
  name?: string
  created: number
  free: boolean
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
    if (typeof id !== 'string') continue
    models.push({
      id,
      name: typeof item.name === 'string' ? item.name : undefined,
      created: typeof item.created === 'number' ? item.created : 0,
      free: isFreeEntry(id, item),
    })
  }
  return models
}

function isFreeEntry(id: string, item: Record<string, unknown>): boolean {
  if (typeof item.isFree === 'boolean') return item.isFree
  if (isFreeId(id)) return true
  const pricing = asRecord(item.pricing)
  if (!pricing) return false
  return isZero(pricing.prompt) && isZero(pricing.completion)
}

function isZero(value: unknown): boolean {
  if (value === undefined || value === null) return true
  if (typeof value === 'number') return value === 0
  if (typeof value === 'string') {
    const parsed = Number.parseFloat(value.trim())
    return Number.isFinite(parsed) && parsed === 0
  }
  return false
}
