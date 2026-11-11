// Node 入口：@hono/node-server。`PROXY_URL` 通过 undici 的 ProxyAgent 注入到全局 fetch。
import { serve } from '@hono/node-server'

import { app } from '../index'
import { Config, validateProxyUrl } from '../config'

async function installProxy(proxyUrl: string): Promise<void> {
  const undici = await import('undici')
  const dispatcher = new undici.ProxyAgent(proxyUrl)
  const proxyFetch = (input: unknown, init?: unknown): Promise<Response> => {
    const options = {
      ...(init as Record<string, unknown> | undefined),
      dispatcher,
    } as unknown as Parameters<typeof undici.fetch>[1]
    return undici.fetch(
      input as unknown as Parameters<typeof undici.fetch>[0],
      options,
    ) as unknown as Promise<Response>
  }
  globalThis.fetch = proxyFetch as typeof fetch
}

const config = Config.fromEnv()
if (config.proxyUrl) {
  validateProxyUrl(config.proxyUrl)
  await installProxy(config.proxyUrl)
}

serve({ fetch: app.fetch, port: config.port }, (info) => {
  console.log(`kilo2api (hono) listening on http://${info.address}:${info.port}`)
})
