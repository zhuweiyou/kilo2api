import { describe, expect, it } from 'vite-plus/test'

import { SseCollector, SseMirror, decorateJson } from '../src/sse'

const encoder = new TextEncoder()
const decoder = new TextDecoder()

const FRAME_REASONING =
  'data: {"id":"gen-1","object":"chat.completion.chunk","model":"m","choices":[{"index":0,"delta":{"content":"","reasoning":"think"},"finish_reason":null}]}\n\n'

function pushAll(mirror: SseMirror, parts: Uint8Array[]): string {
  let out = ''
  for (const part of parts) out += decoder.decode(mirror.push(part))
  out += decoder.decode(mirror.finish())
  return out
}

describe('sse', () => {
  it('mirrors reasoning and done', () => {
    const mirror = new SseMirror()
    const out = pushAll(mirror, [
      encoder.encode(': KILO PROCESSING\n\n'),
      encoder.encode(FRAME_REASONING),
      encoder.encode('data: [DONE]\n\n'),
    ])
    expect(out).toContain('"reasoning_content":"think"')
    expect(out).toContain(': KILO PROCESSING')
    expect(out.trimEnd().endsWith('data: [DONE]')).toBe(true)
    expect(mirror.isDone()).toBe(true)
  })

  it('survives arbitrary byte splits', () => {
    const bytes = encoder.encode(FRAME_REASONING)
    for (let split = 0; split < bytes.length; split++) {
      const mirror = new SseMirror()
      const out = pushAll(mirror, [bytes.slice(0, split), bytes.slice(split)])
      expect(out).toContain('"reasoning_content":"think"')
    }
  })

  it('keeps plain frames untouched', () => {
    const mirror = new SseMirror()
    const out = pushAll(mirror, [
      encoder.encode('data: {"choices":[{"index":0,"delta":{"content":"hi"}}]}\n\n'),
    ])
    expect(out).toContain('"content":"hi"')
    expect(out).not.toContain('reasoning_content')
  })

  it('collects a stream into an object', () => {
    const collector = new SseCollector()
    collector.feedText(
      'data: {"id":"gen-1","model":"m","created":7,"choices":[{"index":0,"delta":{"reasoning":"why"}}]}\n\n' +
        'data: {"choices":[{"index":0,"delta":{"content":"pong"},"finish_reason":"stop"}],"usage":{"total_tokens":5}}\n\n' +
        'data: [DONE]\n\n',
    )
    const value = collector.intoValue() as any
    expect(value.choices[0].message.content).toBe('pong')
    expect(value.choices[0].message.reasoning_content).toBe('why')
    expect(value.id).toBe('gen-1')
    expect(value.usage.total_tokens).toBe(5)
    expect(value.created).toBe(7)
  })

  it('collects tool calls', () => {
    const collector = new SseCollector()
    collector.feedText(
      'data: {"choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"id":"call_1","function":{"name":"run","arguments":"{\\"cmd\\":"}}]}}]}\n\n' +
        'data: {"choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"function":{"arguments":"\\"ls\\"}"}}]},"finish_reason":"tool_calls"}]}\n\n',
    )
    const value = collector.intoValue() as any
    const call = value.choices[0].message.tool_calls[0]
    expect(call.function.name).toBe('run')
    expect(call.function.arguments).toBe('{"cmd":"ls"}')
    expect(value.choices[0].finish_reason).toBe('tool_calls')
  })

  it('decorates non-stream json', () => {
    const raw =
      '{"id":"x","choices":[{"index":0,"message":{"role":"assistant","content":"hi","reasoning":"because"},"finish_reason":"stop"}]}'
    const value = JSON.parse(decorateJson(raw))
    expect(value.choices[0].message.reasoning_content).toBe('because')

    const plain =
      '{"id":"x","choices":[{"index":0,"message":{"content":"hi"},"finish_reason":"stop"}]}'
    expect(decorateJson(plain)).toBe(plain)
  })
})
