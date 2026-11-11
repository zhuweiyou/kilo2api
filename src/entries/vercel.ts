// Vercel Edge Functions 入口：hono/vercel 的 handle 适配 Web 标准 Request。
import { handle } from "hono/vercel"

import { app } from "../index"

export const config = { runtime: "edge" as const }
export default handle(app)
