// Bun 入口：默认导出 { port, fetch }，`bun dist/entries/bun.mjs` 直接跑。
import { app } from "../index"
import { Config } from "../config"

const config = Config.fromEnv()

export default {
  port: config.port,
  fetch: app.fetch,
}
