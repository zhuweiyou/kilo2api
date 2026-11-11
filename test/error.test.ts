import { describe, expect, it } from 'vite-plus/test'

import { localError, transportErrorBody, upstreamErrorBody } from '../src/error'

function errorOf(value: Record<string, unknown>) {
  return value.error as Record<string, unknown>
}

describe('error', () => {
  it('maps paid model auth', () => {
    const body = JSON.stringify({
      error: {
        code: 'PAID_MODEL_AUTH_REQUIRED',
        message: 'You need to sign in to use this model.',
      },
      error_type: 'paid_model_auth_required',
    })
    const error = errorOf(upstreamErrorBody(401, body))
    expect(error.message).toBe('You need to sign in to use this model.')
    expect(error.type).toBe('authentication_error')
    expect(error.code).toBe('upstream_auth_error')
  })

  it('maps rate limit', () => {
    const error = errorOf(
      upstreamErrorBody(429, JSON.stringify({ error: { message: 'slow down' } })),
    )
    expect(error.type).toBe('rate_limit_error')
    expect(error.code).toBe('rate_limit_exceeded')
  })

  it('falls back to plain text', () => {
    const error = errorOf(upstreamErrorBody(500, 'boom'))
    expect(error.message).toBe('boom')
    expect(error.type).toBe('upstream_error')
    expect(error.code).toBe('upstream_error')
  })

  it('builds local errors', () => {
    expect(errorOf(localError('model not found', 'model_not_found')).code).toBe('model_not_found')
    expect(errorOf(transportErrorBody('timeout')).code).toBe('upstream_error')
  })
})
