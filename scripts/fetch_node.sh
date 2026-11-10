#!/usr/bin/env bash
# Vercel 构建期只做一件事：把 Release 里的 addon 下载到 bin/。
# 不编译 Rust，不装工具链；需要仓库是公开的（或配置带 token 的下载地址）。
set -euo pipefail

VERSION="${KILO2API_VERSION:-latest}"
ASSET="kilo2api.linux-x64-gnu.node"

# 优先用显式配置；Vercel 通过 Git 集成部署时会自动注入 VERCEL_GIT_REPO_*。
REPO="${KILO2API_RELEASE_REPO:-zhuweiyou/kilo2api}"
if [ -z "${REPO}" ] && [ -n "${VERCEL_GIT_REPO_OWNER:-}" ] && [ -n "${VERCEL_GIT_REPO_SLUG:-}" ]; then
  REPO="${VERCEL_GIT_REPO_OWNER}/${VERCEL_GIT_REPO_SLUG}"
fi
if [ -z "${REPO}" ]; then
  echo "无法确定仓库：请设置 KILO2API_RELEASE_REPO，或用 Vercel 的 Git 集成部署" >&2
  exit 2
fi

if [ "${VERSION}" = "latest" ]; then
  URL="https://github.com/${REPO}/releases/latest/download/${ASSET}"
else
  URL="https://github.com/${REPO}/releases/download/${VERSION}/${ASSET}"
fi

mkdir -p bin public
curl -fsSL "${URL}" -o "bin/${ASSET}"
chmod +x "bin/${ASSET}"

# 可选：校验发布时生成的 SHA256SUMS（多文件时取本行）。
if [ -n "${KILO2API_NODE_SHA256:-}" ]; then
  echo "${KILO2API_NODE_SHA256}  bin/${ASSET}" | sha256sum -c -
fi

# Vercel 用 @vercel/static-build 处理根目录时要求 outputDirectory 存在且非空。
printf 'User-agent: *\nDisallow:\n' > public/robots.txt
echo "fetched ${URL} -> bin/${ASSET}"
