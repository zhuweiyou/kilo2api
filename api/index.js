// Vercel Edge Function 入口（纯 JS）：直接引用构建产物，避免 Vercel 再编译 TypeScript。
import entry from "../dist/entries/vercel.mjs"

export const config = { runtime: "edge" }
export default entry
