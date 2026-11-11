// 模型列表缓存：TTL 内复用，拉取失败回退旧值；同时维护免费模型集合给闸门用。

import { MODEL_CACHE_TTL_MS } from "./config"
import type { ModelInfo } from "./model"
import type { Upstream } from "./upstream"

export class Catalog {
  private cache: { models: ModelInfo[]; at: number } | null = null
  /** 免费模型 id 集合（闸门里同步读取）。 */
  readonly free = new Set<string>()

  async models(upstream: Upstream): Promise<ModelInfo[]> {
    if (this.cache && Date.now() - this.cache.at < MODEL_CACHE_TTL_MS) {
      return this.cache.models
    }
    try {
      const models = await upstream.models()
      this.store(models)
      return models
    } catch (error) {
      if (this.cache) return this.cache.models
      throw error
    }
  }

  private store(models: ModelInfo[]): void {
    this.free.clear()
    for (const model of models) {
      if (model.free) this.free.add(model.id)
    }
    this.cache = { models, at: Date.now() }
  }
}
