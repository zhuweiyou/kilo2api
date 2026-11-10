.PHONY: fmt clippy test server node worker live docker

fmt:
	cargo fmt --all

clippy:
	cargo clippy --workspace --all-targets -- -D warnings

test:
	cargo test --workspace

server:
	cargo build --release -p kilo2api_server

node:
	bash scripts/build_node.sh

worker:
	cd crates/kilo2api_worker && worker-build --release

live:
	KILO2API_LIVE_TEST=1 cargo test -p kilo2api_server --test live -- --nocapture

docker:
	docker build -t kilo2api:local .
