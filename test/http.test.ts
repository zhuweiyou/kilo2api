import { afterAll, beforeAll, beforeEach, describe, expect, it } from 'vite-plus/test'
import { createServer, type Server } from 'node:http'

import { createApp } from '../src/app'
import type { ConfigOptions } from '../src/config'

const SSE_BODY =
  'data: {"id":"gen-1","object":"chat.completion.chunk","model":"stealth/glyph-cluster","choices":[{"index":0,"delta":{"content":"","reasoning":"hmm"},"finish_reason":null}]}\n\n' +
  'data: {"id":"gen-1","object":"chat.completion.chunk","model":"stealth/glyph-cluster","choices":[{"index":0,"delta":{"content":"pong"},"finish_reason":"stop"}],"usage":{"total_tokens":5}}\n\n' +
  'data: [DONE]\n\n'

const JSON_BODY =
  '{"id":"gen-2","object":"chat.completion","created":1,"model":"nvidia/nemotron-3-ultra-550b-a55b:free","choices":[{"index":0,"message":{"role":"assistant","content":"pong","reasoning":"because"},"finish_reason":"stop"}],"usage":{"total_tokens":5}}'

const MODELS_BODY = JSON.stringify({
  data: [
    { id: 'kilo-auto/free', name: 'Auto Free', created: 1, isFree: true },
    { id: 'stealth/glyph-cluster', isFree: true },
    {
      id: 'anthropic/claude-sonnet-4.5',
      isFree: false,
      pricing: { prompt: '0.000003', completion: '0.000015' },
    },
  ],
})

type Mode = 'json' | 'sse' | 'ratelimit'

let server: Server
let baseUrl = ''
let mode: Mode = 'json'
let calls = 0
let lastBody = ''
let lastHeaders: Record<string, string | string[] | undefined> = {}

function makeApp(defaults?: ConfigOptions) {
  return createApp({ baseUrl, defaults })
}

async function postChat(body: unknown, headers: Record<string, string> = {}) {
  const app = makeApp()
  return app.request('/v1/chat/completions', {
    method: 'POST',
    headers: { 'content-type': 'application/json', ...headers },
    body: JSON.stringify(body),
  })
}

beforeAll(async () => {
  server = createServer((request, response) => {
    if (request.url === '/models') {
      response.writeHead(200, { 'content-type': 'application/json' })
      response.end(MODELS_BODY)
      return
    }
    calls += 1
    let body = ''
    request.on('data', (chunk) => {
      body += chunk
    })
    request.on('end', () => {
      lastBody = body
      lastHeaders = request.headers
      if (mode === 'ratelimit' && calls === 1) {
        response.writeHead(429, { 'content-type': 'application/json' })
        response.end(JSON.stringify({ error: { message: 'slow down' } }))
        return
      }
      if (mode === 'sse') {
        response.writeHead(200, { 'content-type': 'text/event-stream' })
        response.end(SSE_BODY)
        return
      }
      response.writeHead(200, { 'content-type': 'application/json' })
      response.end(JSON_BODY)
    })
  })
  await new Promise<void>((resolve) => server.listen(0, '127.0.0.1', () => resolve()))
  const address = server.address()
  if (!address || typeof address === 'string') throw new Error('failed to bind test server')
  baseUrl = `http://127.0.0.1:${address.port}`
})

afterAll(async () => {
  await new Promise<void>((resolve) => server.close(() => resolve()))
})

beforeEach(() => {
  mode = 'json'
  calls = 0
  lastBody = ''
  lastHeaders = {}
})

describe('http integration', () => {
  it('non-stream mirrors reasoning', async () => {
    const response = await postChat({
      model: 'kilo-auto/free',
      messages: [{ role: 'user', content: 'hi' }],
    })
    expect(response.status).toBe(200)
    const value = await response.json()
    expect(value.choices[0].message.content).toBe('pong')
    expect(value.choices[0].message.reasoning_content).toBe('because')
  })

  it('stream mirrors reasoning and done', async () => {
    mode = 'sse'
    const response = await postChat({
      model: 'kilo-auto/free',
      stream: true,
      messages: [{ role: 'user', content: 'hi' }],
    })
    expect(response.status).toBe(200)
    expect(response.headers.get('content-type') ?? '').toContain('text/event-stream')
    const body = await response.text()
    expect(body).toContain('"reasoning_content":"hmm"')
    expect(body.trimEnd().endsWith('data: [DONE]')).toBe(true)
  })

  it('paid model is 404', async () => {
    const response = await postChat({
      model: 'anthropic/claude-sonnet-4.5',
      messages: [{ role: 'user', content: 'hi' }],
    })
    expect(response.status).toBe(404)
    const value = await response.json()
    expect(value.error.code).toBe('model_not_found')
  })

  it('requires api key when configured', async () => {
    const app = makeApp({ apiKeys: ['secret'] })
    const unauthorized = await app.request('/v1/chat/completions', {
      method: 'POST',
      headers: { 'content-type': 'application/json' },
      body: JSON.stringify({ model: 'auto', messages: [{ role: 'user', content: 'hi' }] }),
    })
    expect(unauthorized.status).toBe(401)

    const authorized = await app.request('/v1/chat/completions', {
      method: 'POST',
      headers: { 'content-type': 'application/json', authorization: 'Bearer secret' },
      body: JSON.stringify({ model: 'auto', messages: [{ role: 'user', content: 'hi' }] }),
    })
    expect(authorized.status).toBe(200)
  })

  it('retries after 429', async () => {
    mode = 'ratelimit'
    const response = await postChat({
      model: 'kilo-auto/free',
      messages: [{ role: 'user', content: 'hi' }],
    })
    expect(response.status).toBe(200)
    expect(calls).toBe(2)
  })

  it('shaping reaches upstream', async () => {
    await postChat({
      model: 'auto',
      stream: false,
      messages: [{ role: 'user', content: 'hi' }],
      tools: [{ type: 'function', function: { name: 'run', parameters: { type: 'object' } } }],
    })
    const body = JSON.parse(lastBody)
    expect(body.model).toBe('kilo-auto/free')
    expect(body.tools.length).toBe(1)
    expect(lastHeaders['http-referer']).toBe('https://kilo.ai/')
    expect(lastHeaders['x-title']).toBe('Kilo Code')
    expect(lastHeaders['authorization']).toBe('Bearer anonymous')
  })

  it('models filters paid entries', async () => {
    const app = makeApp()
    const response = await app.request('/v1/models')
    expect(response.status).toBe(200)
    const value = await response.json()
    expect(value.data.map((item: { id: string }) => item.id)).toEqual([
      'kilo-auto/free',
      'stealth/glyph-cluster',
    ])
  })

  it('gate allows upstream-free model', async () => {
    const response = await postChat({
      model: 'stealth/glyph-cluster',
      messages: [{ role: 'user', content: 'hi' }],
    })
    expect(response.status).toBe(200)
  })
})
