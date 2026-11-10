// 本地用真实 HTTP 跑一遍 Vercel 薄层（api/index.js），不依赖 Vercel 登录。
// 用法：node scripts/local_vercel_test.mjs   （默认 :7103，API_KEY 从环境变量读）
import { createServer } from "node:http"
import { createRequire } from "node:module"

const require = createRequire(import.meta.url)
const handler = require("../api/index.js")
const port = Number(process.env.PORT || 7103)

const server = createServer((req, res) => {
  Promise.resolve(handler(req, res)).catch((error) => {
    if (!res.headersSent) {
      res.writeHead(500, { "content-type": "application/json" })
    }
    res.end(JSON.stringify({ error: { message: String(error?.message || error), code: "local_harness" } }))
  })
})

server.listen(port, "127.0.0.1", () => {
  console.log(`local vercel layer listening on http://127.0.0.1:${port}`)
})

process.on("SIGINT", () => server.close(() => process.exit(0)))
