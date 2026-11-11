# 多阶段构建：
#  - build 阶段用 Vite+（vp pack）把各端入口打成纯 JS 产物；
#  - runtime 阶段只带生产依赖 + dist，运行 `node dist/entries/node.mjs`。
# 部署产物不需要 vite-plus，也不需要任何原生编译。
FROM node:24-slim AS build
WORKDIR /app

RUN npm install -g pnpm

COPY package.json pnpm-lock.yaml* ./
RUN pnpm install

COPY tsconfig.json vite.config.ts ./
COPY src ./src
COPY api ./api
RUN pnpm build

# 去掉 vite-plus 等构建期依赖，只保留运行时依赖（hono / @hono/node-server / undici）
RUN pnpm prune --prod

FROM node:24-slim AS runtime
# 构建期注入版本号，运行时通过 KILO2API_VERSION 透出到 /health。
ARG VERSION="dev"
WORKDIR /app
ENV NODE_ENV=production \
    PORT=8080 \
    KILO2API_VERSION=${VERSION}

COPY --from=build /app/package.json ./
COPY --from=build /app/node_modules ./node_modules
COPY --from=build /app/dist ./dist

EXPOSE 8080
CMD ["node", "dist/entries/node.mjs"]
