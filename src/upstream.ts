// 上游编排：拼请求头、发请求、429/5xx 重试、读错误体。
// 用全局 fetch（Web 标准），因此 Node / Bun / Deno / Workers 共用同一份实现。

import {
  ANONYMOUS_TOKEN,
  CHAT_PATH,
  CONNECT_TIMEOUT_MS,
  DEFAULT_EDITOR_NAME,
  DEFAULT_GATEWAY_BASE_URL,
  DEFAULT_USER_AGENT,
  MAX_ATTEMPTS,
  MODELS_PATH,
} from './config'
import { parseModels, type ModelInfo } from './model'
import { backoff, retryAfterMs, retryable, sleep } from './retry'
import { build } from './shape'
import { errorMessage, machineId, randomHex, uuidV4 } from './util'

export type UpstreamErrorKind = 'status' | 'transport' | 'shape'

export class UpstreamError extends Error {
  readonly kind: UpstreamErrorKind
  readonly status?: number
  readonly body?: string
  readonly retryAfter?: string | null

  constructor(
    kind: UpstreamErrorKind,
    message: string,
    extra: { status?: number; body?: string; retryAfter?: string | null } = {},
  ) {
    super(message)
    this.name = 'UpstreamError'
    this.kind = kind
    this.status = extra.status
    this.body = extra.body
    this.retryAfter = extra.retryAfter ?? null
  }
}

export interface UpstreamResponse {
  status: number
  headers: Headers
  body: ReadableStream<Uint8Array> | null
}

export interface UpstreamOptions {
  baseUrl?: string
  token?: string
  userAgent?: string
  editorName?: string
}

const decoder = new TextDecoder()

/** 读取响应体，最多 limit 字节，返回 UTF-8 文本。 */
export async function readLimited(
  body: ReadableStream<Uint8Array> | null,
  limit: number,
): Promise<string> {
  if (!body) return ''
  const reader = body.getReader()
  const chunks: Uint8Array[] = []
  let total = 0
  try {
    for (;;) {
      const { done, value } = await reader.read()
      if (done) break
      if (!value) continue
      const remaining = limit - total
      if (remaining <= 0) break
      const slice = value.length > remaining ? value.slice(0, remaining) : value
      chunks.push(slice)
      total += slice.length
      if (total >= limit) break
    }
  } finally {
    try {
      await reader.cancel()
    } catch {
      // 忽略取消时的错误。
    }
  }
  let out = ''
  for (const chunk of chunks) out += decoder.decode(chunk, { stream: true })
  out += decoder.decode()
  return out
}

/** 上游客户端元数据（地址、匿名牌、复刻的头）。 */
export class Upstream {
  readonly baseUrl: string
  private readonly token: string
  private readonly userAgent: string
  private readonly editorName: string
  private readonly machineId: string

  constructor(options: UpstreamOptions = {}) {
    this.baseUrl = (options.baseUrl?.trim() || DEFAULT_GATEWAY_BASE_URL).replace(/\/+$/, '')
    this.token = options.token ?? ANONYMOUS_TOKEN
    this.userAgent = options.userAgent ?? DEFAULT_USER_AGENT
    this.editorName = options.editorName ?? DEFAULT_EDITOR_NAME
    this.machineId = machineId()
  }

  private baseHeaders(): Record<string, string> {
    return {
      authorization: `Bearer ${this.token}`,
      'content-type': 'application/json',
      accept: 'application/json',
      'user-agent': this.userAgent,
      'http-referer': 'https://kilo.ai/',
      'x-title': 'Kilo Code',
      'x-kilocode-editorname': this.editorName,
      'x-kilocode-machineid': this.machineId,
      'x-kilocode-taskid': uuidV4(),
      'x-kilocode-projectid': randomHex(20),
    }
  }

  private async send(
    url: string,
    method: string,
    headers: Record<string, string>,
    body?: string,
  ): Promise<UpstreamResponse> {
    const controller = new AbortController()
    const timer = setTimeout(() => controller.abort(), CONNECT_TIMEOUT_MS)
    try {
      const response = await fetch(url, {
        method,
        headers,
        body,
        signal: controller.signal,
      })
      return { status: response.status, headers: response.headers, body: response.body }
    } finally {
      clearTimeout(timer)
    }
  }

  /** 整形 + 重试后返回 200 的上游响应（流式正文由调用方接管）。 */
  async chat(payload: Record<string, unknown>, model: string): Promise<UpstreamResponse> {
    let serialized: string
    try {
      serialized = JSON.stringify(build(payload, model))
    } catch (error) {
      throw new UpstreamError('shape', errorMessage(error))
    }
    return this.sendChat(serialized)
  }

  private async sendChat(serialized: string): Promise<UpstreamResponse> {
    const url = `${this.baseUrl}${CHAT_PATH}`
    let last: { status: number; body: string; retryAfter: string | null } | null = null

    for (let attempt = 0; attempt < MAX_ATTEMPTS; attempt++) {
      try {
        const response = await this.send(url, 'POST', this.baseHeaders(), serialized)
        if (response.status === 200) return response

        const retryAfter = response.headers.get('retry-after')
        const body = await readLimited(response.body, 64 * 1024)
        last = { status: response.status, body, retryAfter }
        const canRetry = attempt + 1 < MAX_ATTEMPTS && retryable(response.status)
        if (!canRetry) break
        await sleep(retryAfterMs(retryAfter) ?? backoff(attempt))
      } catch (error) {
        if (attempt + 1 === MAX_ATTEMPTS) {
          throw new UpstreamError('transport', errorMessage(error))
        }
        await sleep(backoff(attempt))
      }
    }

    if (last) {
      throw new UpstreamError('status', `upstream HTTP ${last.status}: ${last.body.trim()}`, {
        status: last.status,
        body: last.body,
        retryAfter: last.retryAfter,
      })
    }
    throw new UpstreamError('transport', 'upstream request failed')
  }

  /** 拉取模型列表并解析成 `ModelInfo`。 */
  async models(): Promise<ModelInfo[]> {
    let response: UpstreamResponse
    try {
      response = await this.send(`${this.baseUrl}${MODELS_PATH}`, 'GET', this.baseHeaders())
    } catch (error) {
      throw new UpstreamError('transport', errorMessage(error))
    }
    if (response.status !== 200) {
      const body = await readLimited(response.body, 64 * 1024)
      throw new UpstreamError('status', `upstream HTTP ${response.status}: ${body.trim()}`, {
        status: response.status,
        body,
      })
    }
    const body = await readLimited(response.body, 32 * 1024 * 1024)
    try {
      return parseModels(body)
    } catch (error) {
      throw new UpstreamError('shape', errorMessage(error))
    }
  }
}
