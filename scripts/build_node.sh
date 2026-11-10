#!/usr/bin/env bash
# 产出 Vercel 用的原生 addon：kilo2api.linux-x64-gnu.node
#
# 三种模式（优先级从上到下）：
#   1. KILO2API_NODE_URL=<url>   直接下载 Release 里的预编译产物（Vercel 构建期推荐）
#   2. KILO2API_NODE_BIN=<path>  用本地已有的 .node
#   3. 没有以上变量：Linux x86_64 本机 cargo 编译，其它平台走 rust:bookworm 容器
set -euo pipefail

TARGET="${TARGET:-x86_64-unknown-linux-gnu}"
OUT_DIR="${OUT_DIR:-bin}"
NODE_OUT="${OUT_DIR}/kilo2api.linux-x64-gnu.node"

mkdir -p "${OUT_DIR}" public
# Vercel 用 @vercel/static-build 处理根目录时要求 outputDirectory 存在且非空。
printf 'User-agent: *\nDisallow:\n' > public/robots.txt

if [ -n "${KILO2API_NODE_URL:-}" ]; then
  curl -fsSL "${KILO2API_NODE_URL}" -o "${NODE_OUT}"
  chmod +x "${NODE_OUT}"
  echo "downloaded ${KILO2API_NODE_URL} -> ${NODE_OUT}"
  exit 0
fi

if [ -n "${KILO2API_NODE_BIN:-}" ]; then
  cp "${KILO2API_NODE_BIN}" "${NODE_OUT}"
  chmod +x "${NODE_OUT}"
  echo "copied ${KILO2API_NODE_BIN} -> ${NODE_OUT}"
  exit 0
fi

build_native() {
  if ! command -v cargo >/dev/null 2>&1; then
    curl --proto '=https' --tlsv1.2 -sSf https://sh.rustup.rs | sh -s -- -y --profile minimal
    # shellcheck disable=SC1091
    . "$HOME/.cargo/env"
  fi
  rustup target add "${TARGET}"
  cargo build -p kilo2api_node --release --target "${TARGET}"
  # Rust 的 lib 名是 kilo2api_node（标识符要求）；分发文件名固定为 kilo2api.<platform>.node。
  cp "target/${TARGET}/release/libkilo2api_node.so" "${NODE_OUT}"
  chmod +x "${NODE_OUT}"
}

if [ "$(uname -s)" = "Linux" ] && [ "$(uname -m)" = "x86_64" ]; then
  build_native
else
  echo "non-linux host: building ${TARGET} inside docker"
  docker run --rm \
    -v "${PWD}":/src -w /src \
    -e CARGO_NET_RETRY=10 \
    rust:bookworm \
    bash -c "rustup target add ${TARGET} && cargo build -p kilo2api_node --release --target ${TARGET} && mkdir -p ${OUT_DIR} && cp target/${TARGET}/release/libkilo2api_node.so ${NODE_OUT} && chmod +x ${NODE_OUT}"
fi

ls -la "${OUT_DIR}"
