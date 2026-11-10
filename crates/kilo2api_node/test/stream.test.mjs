import { createServer } from "node:http"
import { createRequire } from "node:module"
import { after, before, test } from "node:test"
import assert from "node:assert/strict"

const require = createRequire(import.meta.url)

const SSE = [
  `data: {"id":"gen-1","object":"chat.completion.chunk","model":"stealth/glyph-cluster","choices":[{"index":0,"delta":{"content":"","reasoning":"hmm"},"finish_reason":null}]}\n\n`,
  `data: {"id":"gen-1","object":"chat.completion.chunk","model":"stealth/glyph-cluster","choices":[{"index":0,"delta":{"content":"pong"},"finish_reason":"stop"}],"usage":{"total_tokens":5}}\n\n`,
  `data: [DONE]\n\n`,
].join("")

const JSON_BODY = JSON.stringify({
  id: "gen-2",
  object: "chat.completion",
  created: 1,
  model: "nvidia/nemotron-3-ultra-550b-a55b:free",
  choices: [
    { index: 0, message: { role: "assistant", content: "pong", reasoning: "because" }, finish_reason: "stop" },
  ],
  usage: { total_tokens: 5 },
})

let server
let baseUrl
let lastHeaders

before(async () => {
  server = createServer((req, res) => {
    let raw = ""
    req.on("data", (chunk) => (raw += chunk))
    req.on("end", () => {
      lastHeaders = req.headers
      if (req.url === "/models") {
        res.writeHead(200, { "content-type": "application/json" })
        res.end(
          JSON.stringify({
            data: [
              { id: "kilo-auto/free", name: "Auto Free", created: 1, isFree: true },
              { id: "stealth/glyph-cluster", isFree: true },
              { id: "anthropic/claude-sonnet-4.5", isFree: false },
            ],
          }),
        )
        return
      }
      const payload = JSON.parse(raw || "{}")
      if (payload.model === "anthropic/claude-sonnet-4.5") {
        res.writeHead(200, { "content-type": "application/json" })
        res.end(JSON_BODY)
        return
      }
      if (payload.stream === true) {
        res.writeHead(200, { "content-type": "text/event-stream" })
        res.end(SSE)
        return
      }
      res.writeHead(200, { "content-type": "application/json" })
      res.end(JSON_BODY)
    })
  })
  await new Promise((resolve) => server.listen(0, "127.0.0.1", resolve))
  baseUrl = `http://127.0.0.1:${server.address().port}`
})

after(() => server?.close())

function loadAddon() {
  const candidates = [
    "../kilo2api.win32-x64-msvc.node",
    "../kilo2api.linux-x64-gnu.node",
    "../kilo2api.darwin-arm64.node",
  ]
  for (const candidate of candidates) {
    try {
      return require(candidate)
    } catch {
      // try next
    }
  }
  throw new Error("no built .node artifact found; run the build script first")
}

const native = loadAddon()

test("chatStream mirrors reasoning_content and [DONE]", async () => {
  native.configure({ baseUrl })
  let streamed = ""
  const result = await native.chatStream(
    JSON.stringify({ model: "kilo-auto/free", stream: true, messages: [{ role: "user", content: "hi" }] }),
    (chunk) => (streamed += chunk),
  )
  assert.equal(result.status, 200)
  assert.ok(result.bytes > 0)
  assert.match(streamed, /"reasoning_content":"hmm"/)
  assert.match(streamed, /data: \[DONE\]/)
})

test("chat returns decorated JSON", async () => {
  native.configure({ baseUrl })
  const result = await native.chat(
    JSON.stringify({ model: "kilo-auto/free", messages: [{ role: "user", content: "hi" }] }),
  )
  assert.equal(result.status, 200)
  const value = JSON.parse(result.body)
  assert.equal(value.choices[0].message.content, "pong")
  assert.equal(value.choices[0].message.reasoning_content, "because")
})

test("gate rejects paid models with 404", async () => {
  native.configure({ baseUrl })
  const result = await native.chatStream(
    JSON.stringify({
      model: "anthropic/claude-sonnet-4.5",
      messages: [{ role: "user", content: "hi" }],
    }),
    () => {},
  )
  assert.equal(result.status, 404)
  assert.equal(JSON.parse(result.body).error.code, "model_not_found")
})

test("requests carry the official client headers", async () => {
  native.configure({ baseUrl })
  const result = await native.chat(JSON.stringify({ model: "auto", messages: [{ role: "user", content: "hi" }] }))
  assert.equal(result.status, 200)
  assert.equal(lastHeaders["http-referer"], "https://kilo.ai/")
  assert.equal(lastHeaders["x-title"], "Kilo Code")
  assert.equal(lastHeaders["authorization"], "Bearer anonymous")
})

test("models filters paid entries", async () => {
  native.configure({ baseUrl })
  const value = JSON.parse(await native.models())
  const ids = value.data.map((item) => item.id)
  assert.deepEqual(ids, ["kilo-auto/free", "stealth/glyph-cluster"])
})
