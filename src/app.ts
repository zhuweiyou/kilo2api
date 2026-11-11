// Hono 应用：只暴露 OpenAI 兼容面。
// 全部基于 Web 标准 API（fetch / Request / Response / ReadableStream），多端通用。

import { Hono, type Context } from "hono"
import { cors } from "hono/cors"
import type { ContentfulStatusCode } from "hono/utils/http-status"

import { Catalog } from "./catalog"
import {
  Config,
  DEFAULT_MODEL,
  FREE_ONLY,
  MAX_BODY_BYTES,
  type ConfigOptions,
  type EnvSource,
} from "./config"
import { localError, transportErrorBody, upstreamErrorBody } from "./error"
import { lookupIp } from "./ipinfo"
import { Gate, GateError } from "./gate"
import { SseCollector, SseMirror, decorateJson } from "./sse"
import { Upstream, UpstreamError, readLimited, type UpstreamResponse } from "./upstream"
import { asRecord, errorMessage } from "./util"

export interface CreateAppOptions {
  /** 覆盖上游网关地址（测试或自建镜像用）。 */
  baseUrl?: string
  /** 默认配置，优先级低于请求环境（c.env）。 */
  defaults?: ConfigOptions
}

export const ENDPOINTS = [
  "/v1/chat/completions",
  "/chat/completions",
  "/v1/models",
  "/models",
  "/health",
  "/ip",
  "/",
]

const CORS_HEADERS = ["Authorization", "X-API-Key", "x-api-key", "Content-Type"]

function toStatus(status: number): ContentfulStatusCode {
  return status as ContentfulStatusCode
}

function bearerFrom(headers: Headers): string {
  const raw = (headers.get("authorization") ?? headers.get("x-api-key") ?? "").trim()
  if (raw.toLowerCase().startsWith("bearer ")) return raw.slice(7).trim()
  return raw
}

function sseHeaders(): Record<string, string> {
  return {
    "content-type": "text/event-stream; charset=utf-8",
    "cache-control": "no-cache, no-transform",
    "x-accel-buffering": "no",
  }
}

function mirrorStream(body: ReadableStream<Uint8Array>): ReadableStream<Uint8Array> {
  const mirror = new SseMirror()
  return body.pipeThrough(
    new TransformStream<Uint8Array, Uint8Array>({
      transform(chunk, controller) {
        const out = mirror.push(chunk)
        if (out.byteLength > 0) controller.enqueue(out)
      },
      flush(controller) {
        const tail = mirror.finish()
        if (tail.byteLength > 0) controller.enqueue(tail)
      },
    }),
  )
}

export function createApp(options: CreateAppOptions = {}): Hono<{ Bindings: EnvSource }> {
  const catalog = new Catalog()
  const gate = new Gate(FREE_ONLY, DEFAULT_MODEL)
  gate.knownFree = (model) => catalog.free.has(model)

  const app = new Hono<{ Bindings: EnvSource }>()

  app.use(
    "*",
    cors({
      origin: "*",
      allowMethods: ["GET", "POST", "OPTIONS"],
      allowHeaders: CORS_HEADERS,
    }),
  )

  const configFor = (env: EnvSource | undefined): Config =>
    Config.fromEnv(env ?? {}, options.defaults ?? {})

  const upstreamFor = (config: Config): Upstream =>
    new Upstream({ baseUrl: options.baseUrl ?? config.baseUrl })

  const jsonError = (
    c: Context<{ Bindings: EnvSource }>,
    status: number,
    message: string,
    code: string,
  ) => c.json(localError(message, code), toStatus(status))

  const healthPayload = (config: Config) => ({
    status: "ok",
    version: config.version,
    endpoints: ENDPOINTS,
    proxy: config.proxyUrl !== null,
  })

  app.get("/", (c) => c.json(healthPayload(configFor(c.env))))
  app.get("/health", (c) => c.json(healthPayload(configFor(c.env))))

  app.get("/ip", async (c) => {
    const result = await lookupIp()
    if (!result) {
      return c.json(transportErrorBody("all IP providers failed"), 502)
    }
    return c.json({ ip: result.ip, source: result.source })
  })

  const models = async (c: Context<{ Bindings: EnvSource }>) => {
    const config = configFor(c.env)
    if (!config.authorized(bearerFrom(c.req.raw.headers))) {
      return jsonError(c, 401, "Invalid API key", "invalid_api_key")
    }
    const upstream = upstreamFor(config)
    try {
      const list = await catalog.models(upstream)
      const data = list
        .filter((model) => !FREE_ONLY || model.free)
        .map((model) => {
          const item: Record<string, unknown> = {
            id: model.id,
            object: "model",
            created: model.created,
            owned_by: "kilo",
          }
          if (model.name !== undefined) item.name = model.name
          if (model.contextLength !== undefined) item.context_length = model.contextLength
          item.architecture = {
            input_modalities: model.inputModalities,
            output_modalities: model.outputModalities,
          }
          if (model.contextLength !== undefined || model.maxCompletionTokens !== undefined) {
            const topProvider: Record<string, unknown> = {}
            if (model.contextLength !== undefined) topProvider.context_length = model.contextLength
            if (model.maxCompletionTokens !== undefined) {
              topProvider.max_completion_tokens = model.maxCompletionTokens
            }
            item.top_provider = topProvider
          }
          if (model.supportedParameters.length > 0) {
            item.supported_parameters = model.supportedParameters
          }
          return item
        })
      return c.json({ object: "list", data })
    } catch (error) {
      return c.json(transportErrorBody(errorMessage(error)), 502)
    }
  }
  app.get("/v1/models", models)
  app.get("/models", models)

  const gateErrorResponse = (c: Context<{ Bindings: EnvSource }>, error: unknown) => {
    if (error instanceof GateError) {
      const status = error.modelNotFound ? 404 : 400
      const code = error.modelNotFound ? "model_not_found" : "invalid_request"
      return jsonError(c, status, error.reason, code)
    }
    return jsonError(c, 400, "invalid request", "invalid_request")
  }

  const chat = async (c: Context<{ Bindings: EnvSource }>) => {
    const config = configFor(c.env)
    if (!config.authorized(bearerFrom(c.req.raw.headers))) {
      return jsonError(c, 401, "Invalid API key", "invalid_api_key")
    }

    const raw = await c.req.text()
    if (new TextEncoder().encode(raw).byteLength > MAX_BODY_BYTES) {
      return jsonError(c, 413, "request body too large", "payload_too_large")
    }

    let payload: Record<string, unknown>
    try {
      const parsed: unknown = JSON.parse(raw)
      const record = asRecord(parsed)
      if (!record) throw new Error("payload is not an object")
      payload = record
    } catch {
      return jsonError(c, 400, "Invalid JSON body", "invalid_json")
    }

    const upstream = upstreamFor(config)
    let model: string
    try {
      model = gate.resolve(payload)
    } catch (error) {
      if (error instanceof GateError && error.modelNotFound) {
        try {
          await catalog.models(upstream)
        } catch {
          // 刷新失败就沿用旧集合。
        }
        try {
          model = gate.resolve(payload)
        } catch (retryError) {
          return gateErrorResponse(c, retryError)
        }
      } else {
        return gateErrorResponse(c, error)
      }
    }

    const stream = payload.stream === true

    try {
      const response = await upstream.chat(payload, model)
      if (stream) {
        if (!response.body) {
          return new Response(null, { status: 200, headers: sseHeaders() })
        }
        return new Response(mirrorStream(response.body), {
          status: 200,
          headers: sseHeaders(),
        })
      }
      return await nonStreamResponse(response)
    } catch (error) {
      if (error instanceof UpstreamError && error.kind === "status" && error.status !== undefined) {
        const response = c.json(
          upstreamErrorBody(error.status, error.body ?? ""),
          toStatus(error.status),
        )
        if (error.retryAfter) response.headers.set("retry-after", error.retryAfter)
        return response
      }
      return c.json(transportErrorBody(errorMessage(error)), 502)
    }
  }
  app.post("/v1/chat/completions", chat)
  app.post("/chat/completions", chat)

  app.notFound((c) => c.json(localError("Not found", "not_found"), 404))

  return app
}

/** 上游给流但客户端要 JSON 时聚合；给完整 JSON 时补 reasoning_content。 */
async function nonStreamResponse(response: UpstreamResponse): Promise<Response> {
  const contentType = response.headers.get("content-type") ?? ""
  const buffer = await readLimited(response.body, MAX_BODY_BYTES)
  if (contentType.includes("text/event-stream")) {
    const collector = new SseCollector()
    collector.feedText(buffer)
    return Response.json(collector.intoValue())
  }
  const decorated = decorateJson(buffer)
  try {
    return Response.json(JSON.parse(decorated))
  } catch {
    return Response.json(transportErrorBody("upstream returned invalid JSON"), { status: 502 })
  }
}
