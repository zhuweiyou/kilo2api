import { defineConfig } from "vite-plus"

// Vite+ 只在开发与构建阶段使用：`vp pack`（tsdown/rolldown）把各端入口打成可直接运行的 ESM 产物。
// 部署端只需要 Node/Bun/Deno/边缘运行时，不需要 vite-plus，也不需要任何原生编译。
export default defineConfig({
  fmt: {
    singleQuote: false,
    semi: false,
  },
  test: {
    include: ["test/**/*.test.ts"],
    environment: "node",
    testTimeout: 15000,
  },
  pack: {
    entry: {
      index: "src/index.ts",
      "entries/node": "src/entries/node.ts",
      "entries/bun": "src/entries/bun.ts",
      "entries/deno": "src/entries/deno.ts",
      "entries/cloudflare": "src/entries/cloudflare.ts",
      "entries/vercel": "src/entries/vercel.ts",
    },
    format: ["esm"],
    outDir: "dist",
    sourcemap: true,
    clean: true,
    // 应用产物不需要类型声明；若发布成库再把 dts 打开。
    dts: false,
  },
})
