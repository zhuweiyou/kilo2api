// Vercel 薄层：加载 Rust 原生 addon（napi-rs），只做路由、鉴权、SSE 写出。
// 业务逻辑（整形、闸门、重试、SSE 镜像）全在 Rust 里。
// Vercel 上固定是 linux-x64-gnu；本地联调时允许加载当前平台的产物。
const path = require("node:path")

function loadNative() {
  const binDir = path.join(__dirname, "..", "bin")
  const candidates = [
    "kilo2api.linux-x64-gnu.node",
    "kilo2api.win32-x64-msvc.node",
    "kilo2api.darwin-arm64.node",
  ]
  const errors = []
  for (const candidate of candidates) {
    try {
      return require(path.join(binDir, candidate))
    } catch (error) {
      errors.push(`${candidate}: ${error.code || error.message}`)
    }
  }
  throw new Error(`无法加载 addon（先运行 scripts/build_node.sh）：\n${errors.join("\n")}`)
}

const native = loadNative()

const CORS = {
  "access-control-allow-origin": "*",
  "access-control-allow-methods": "GET, POST, OPTIONS",
  "access-control-allow-headers": "Authorization, X-API-Key, x-api-key, Content-Type",
}

const CHAT_PATHS = ["/v1/chat/completions", "/chat/completions"]
const MODEL_PATHS = ["/v1/models", "/models"]

let configured = false

function ensureConfigured() {
  if (configured) return
  native.configure({
    apiKey: process.env.API_KEY,
    debug: process.env.DEBUG === "true",
    proxyUrl: process.env.PROXY_URL,
  })
  configured = true
}

function authorized(req) {
  const configuredKeys = (process.env.API_KEY || "")
    .split(",")
    .map((value) => value.trim())
    .filter(Boolean)
  if (configuredKeys.length === 0) return true
  const header = req.headers.authorization || req.headers["x-api-key"] || ""
  const token = header.toLowerCase().startsWith("bearer ") ? header.slice(7).trim() : header.trim()
  return configuredKeys.includes(token)
}

function sendJson(res, status, payload) {
  const body = JSON.stringify(payload)
  res.writeHead(status, {
    ...CORS,
    "content-type": "application/json; charset=utf-8",
    "content-length": Buffer.byteLength(body),
  })
  res.end(body)
}

function errorPayload(message, code) {
  return { error: { message, type: "invalid_request_error", code } }
}

function readBody(req) {
  return new Promise((resolve, reject) => {
    const chunks = []
    req.on("data", (chunk) => chunks.push(chunk))
    req.on("end", () => resolve(Buffer.concat(chunks).toString("utf8")))
    req.on("error", reject)
  })
}

module.exports = async function handler(req, res) {
  try {
    ensureConfigured()
  } catch (error) {
    return sendJson(res, 500, errorPayload(String(error?.message || error), "init_error"))
  }

  const url = new URL(req.url, `http://${req.headers.host || "localhost"}`)
  const path = url.pathname.replace(/\/+$/, "") || "/"

  if (req.method === "OPTIONS") {
    res.writeHead(204, CORS)
    return res.end()
  }

  if (path === "/" || path === "/health") {
    res.writeHead(200, { ...CORS, "content-type": "application/json; charset=utf-8" })
    return res.end(native.health())
  }

  const isChat = CHAT_PATHS.includes(path)
  const isModels = MODEL_PATHS.includes(path)
  if (!isChat && !isModels) {
    if (path === "/ip") {
      return sendJson(res, 200, { runtime: "vercel", upstream: "ai-gateway.kilo.ai" })
    }
    return sendJson(res, 404, errorPayload("Not found", "not_found"))
  }

  if (!authorized(req)) {
    return sendJson(res, 401, errorPayload("Invalid API key", "invalid_api_key"))
  }

  if (isModels) {
    try {
      const body = await native.models()
      res.writeHead(200, { ...CORS, "content-type": "application/json; charset=utf-8" })
      return res.end(body)
    } catch (error) {
      return sendJson(res, 502, errorPayload(String(error?.message || error), "upstream_error"))
    }
  }

  const raw = await readBody(req)
  let payload
  try {
    payload = JSON.parse(raw)
  } catch {
    return sendJson(res, 400, errorPayload("Invalid JSON body", "invalid_json"))
  }

  if (payload?.stream !== true) {
    const result = await native.chat(raw)
    return sendJson(res, result.status, JSON.parse(result.body))
  }

  let started = false
  const result = await native.chatStream(raw, (chunk) => {
    if (!started) {
      res.writeHead(200, {
        ...CORS,
        "content-type": "text/event-stream; charset=utf-8",
        "cache-control": "no-cache, no-transform",
        "x-accel-buffering": "no",
      })
      started = true
    }
    res.write(chunk)
  })

  if (!started) {
    const body = result.body ? JSON.parse(result.body) : errorPayload("upstream stream error", "upstream_error")
    return sendJson(res, result.status || 502, body)
  }
  res.end()
}
