# 构建阶段：静态链接 musl 二进制（纯 rustls，不依赖 OpenSSL）。
FROM rust:bookworm AS builder

ARG VERSION=dev
ENV KILO2API_VERSION=${VERSION}

WORKDIR /src
COPY Cargo.toml rust-toolchain.toml ./
COPY crates ./crates
RUN rustup target add x86_64-unknown-linux-musl \
    && cargo build --release -p kilo2api_server --target x86_64-unknown-linux-musl

FROM gcr.io/distroless/static-debian12:nonroot
COPY --from=builder /src/target/x86_64-unknown-linux-musl/release/kilo2api /kilo2api
ENV PORT=8080
EXPOSE 8080
ENTRYPOINT ["/kilo2api"]
