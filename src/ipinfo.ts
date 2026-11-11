// 查询出口 IP：多个供应商并发竞速，谁先返回有效 IP 用谁。
// 全部走 fetch，Node / Bun / Deno / Workers 行为一致。

export interface IpResult {
  ip: string
  source: string
}

const PROVIDER_TIMEOUT_MS = 8000
const IPV4_PATTERN = /\b\d{1,3}(?:\.\d{1,3}){3}\b/

async function getText(url: string): Promise<string | null> {
  const controller = new AbortController()
  const timer = setTimeout(() => controller.abort(), PROVIDER_TIMEOUT_MS)
  try {
    const response = await fetch(url, { signal: controller.signal })
    if (!response.ok) return null
    return await response.text()
  } catch {
    return null
  } finally {
    clearTimeout(timer)
  }
}

function findIp(text: string): string | null {
  const match = text.match(IPV4_PATTERN)
  return match ? match[0] : null
}

async function fromIpQuery(): Promise<IpResult | null> {
  const text = await getText("https://api.ipquery.io")
  if (!text) return null
  const ip = findIp(text)
  return ip ? { ip, source: "https://api.ipquery.io" } : null
}

async function fromIpApi(): Promise<IpResult | null> {
  const text = await getText("http://ip-api.com/json")
  if (!text) return null
  const ip = findIp(text)
  return ip ? { ip, source: "http://ip-api.com/json" } : null
}

async function fromCloudflareTrace(): Promise<IpResult | null> {
  const text = await getText("https://1.1.1.1/cdn-cgi/trace")
  if (!text) return null
  let ip = ""
  for (const line of text.split("\n")) {
    const separator = line.indexOf("=")
    if (separator === -1) continue
    const key = line.slice(0, separator).trim()
    const value = line.slice(separator + 1).trim()
    if (key === "ip" && value.length > 0) {
      ip = value
      break
    }
  }
  return ip ? { ip, source: "https://1.1.1.1/cdn-cgi/trace" } : null
}

/** 并发请求所有供应商，返回第一个拿到有效 IP 的结果。 */
export async function lookupIp(): Promise<IpResult | null> {
  const attempts = [fromIpQuery(), fromIpApi(), fromCloudflareTrace()].map(async (pending) => {
    const result = await pending
    if (!result || result.ip.length === 0) throw new Error("no ip")
    return result
  })
  try {
    return await Promise.any(attempts)
  } catch {
    return null
  }
}
