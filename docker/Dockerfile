# 纯 Go 运行时：静态二进制 + CA 证书，镜像里没有运行时依赖。
FROM golang:1.27-alpine AS build
ARG VERSION="dev"
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 GOOS=linux go build -trimpath -buildvcs=false \
    -ldflags "-s -w -X kilo2api/internal/config.Version=${VERSION}" -o /out/kilo2api ./cmd/kilo2api

FROM scratch
COPY --from=build /etc/ssl/certs/ca-certificates.crt /etc/ssl/certs/ca-certificates.crt
COPY --from=build /out/kilo2api /kilo2api
ENV PORT=8080
EXPOSE 8080
USER 65534:65534
ENTRYPOINT ["/kilo2api"]
