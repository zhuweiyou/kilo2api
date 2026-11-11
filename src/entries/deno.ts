// Deno 入口：`deno run --allow-net --allow-env dist/entries/deno.mjs`。
import { app } from '../index'
import { Config } from '../config'

interface DenoRuntime {
  serve: (
    options: { port?: number; hostname?: string },
    handler: (request: Request) => Response | Promise<Response>,
  ) => unknown
}

const runtime = globalThis as unknown as { Deno?: DenoRuntime }
if (!runtime.Deno) {
  throw new Error('Deno runtime not found: run this entry with `deno run`')
}

const config = Config.fromEnv()
runtime.Deno.serve({ port: config.port }, (request) => app.fetch(request))
