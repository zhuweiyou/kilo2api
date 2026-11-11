// 上游/本地错误 → OpenAI 风格错误体。

import { asRecord, asString } from './util'

export interface ParsedUpstreamError {
  message?: string
  code?: string
}

/** 解析上游错误正文里的 message / code。 */
export function parseUpstream(body: string): ParsedUpstreamError {
  let value: unknown
  try {
    value = JSON.parse(body)
  } catch {
    const text = body.trim()
    return text ? { message: text } : {}
  }

  const root = asRecord(value)
  const error = root ? asRecord(root.error) : null

  const message =
    (error && asString(error.message)) ?? (root && asString(root.message)) ?? undefined

  let code: string | undefined
  if (error) {
    if (typeof error.code === 'string') code = error.code
    else if (typeof error.code === 'number') code = String(error.code)
    else if (typeof error.type === 'string') code = error.type
  }
  if (!code && root && typeof root.error_type === 'string') code = root.error_type

  return { message, code }
}

function normalizeCode(status: number, upstream: string | undefined): string {
  const code = (upstream ?? '').toLowerCase()
  switch (code) {
    case 'paid_model_auth_required':
    case 'authentication_required':
    case 'invalid_token':
      return 'upstream_auth_error'
    case '':
      if (status === 429) return 'rate_limit_exceeded'
      if (status >= 401 && status <= 403) return 'upstream_auth_error'
      if (status === 404) return 'model_not_found'
      if (status >= 400 && status <= 499) return 'upstream_invalid_request'
      return 'upstream_error'
    default:
      return code
  }
}

const STATUS_TEXT: Record<number, string> = {
  400: 'Bad Request',
  401: 'Unauthorized',
  402: 'Payment Required',
  403: 'Forbidden',
  404: 'Not Found',
  408: 'Request Timeout',
  429: 'Too Many Requests',
  500: 'Internal Server Error',
  502: 'Bad Gateway',
  503: 'Service Unavailable',
  504: 'Gateway Timeout',
}

/** 上游非 2xx → OpenAI 错误体。 */
export function upstreamErrorBody(status: number, body: string): Record<string, unknown> {
  const { message, code } = parseUpstream(body)
  const text = message ?? `Upstream returned ${status} ${STATUS_TEXT[status] ?? 'Upstream error'}`
  const type =
    status === 429
      ? 'rate_limit_error'
      : status >= 401 && status <= 403
        ? 'authentication_error'
        : status >= 400 && status <= 499
          ? 'invalid_request_error'
          : 'upstream_error'
  return { error: { message: text, type, code: normalizeCode(status, code) } }
}

/** 本地校验错误体。 */
export function localError(message: string, code: string): Record<string, unknown> {
  return { error: { message, type: 'invalid_request_error', code } }
}

/** 传输层失败（连不上、超时等）→ 502 语义的错误体。 */
export function transportErrorBody(message: string): Record<string, unknown> {
  return {
    error: {
      message: `Upstream error: ${message}`,
      type: 'upstream_error',
      code: 'upstream_error',
    },
  }
}
