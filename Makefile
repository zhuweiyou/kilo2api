GO_VERSION ?= 1.27.3
VERSION ?= $(shell short=$$(git rev-parse --short HEAD 2>/dev/null); base=$$(git describe --tags --abbrev=0 --match 'v*' 2>/dev/null); base=$${base#v}; if [ -n "$$short" ]; then echo "$${base:-dev}-SNAPSHOT-$$short"; else echo dev; fi)
LDFLAGS = -s -w -X kilo2api/internal/config.Version=$(VERSION)

.PHONY: build build-vercel run test vet fmt fmt-check lint check docker docker-run clean

build:
	mkdir -p bin
	CGO_ENABLED=0 go build -trimpath -buildvcs=false -ldflags "$(LDFLAGS)" -o bin/kilo2api ./cmd/kilo2api

# Vercel 构建：编译 linux amd64 二进制到 bin/，并用 public/robots.txt 占位。
build-vercel:
	@if ! command -v go >/dev/null 2>&1; then \
		echo "go not found, downloading $(GO_VERSION)"; \
		curl -fsSL "https://go.dev/dl/go$(GO_VERSION).linux-amd64.tar.gz" -o /tmp/go.tar.gz; \
		tar -C /tmp -xzf /tmp/go.tar.gz; \
		export PATH="/tmp/go/bin:$$PATH"; \
	fi; \
	mkdir -p bin public; \
	printf 'User-agent: *\nDisallow:\n' > public/robots.txt; \
	CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -trimpath -buildvcs=false -ldflags "$(LDFLAGS)" -o bin/kilo2api ./cmd/kilo2api; \
	chmod +x bin/kilo2api; \
	ls -la bin

run:
	go run ./cmd/kilo2api

test:
	go test ./...

vet:
	go vet ./...

fmt:
	gofmt -w .

fmt-check:
	@out="$$(gofmt -l .)"; if [ -n "$$out" ]; then echo "$$out"; exit 1; fi

lint:
	golangci-lint run ./...

check: fmt-check vet lint test

docker:
	docker build -f docker/Dockerfile -t kilo2api:local .

docker-run:
	docker run --rm -p 8080:8080 -e API_KEY=$(API_KEY) kilo2api:local

clean:
	rm -rf bin public
