.PHONY: tools fmt fmt-check lint test smoke coverage verify hooks build linux probe install-hooks test-all

tools:
	python3 scripts/quality.py tools
fmt:
	python3 scripts/quality.py fmt
	gofmt -w .
fmt-check:
	python3 scripts/quality.py fmt-check
lint:
	python3 scripts/quality.py lint
	@unformatted=$$(gofmt -l .); if [ -n "$$unformatted" ]; then echo "以下文件未 gofmt:"; echo "$$unformatted"; exit 1; fi
	CGO_ENABLED=0 go vet ./...
	@echo "lint ok"
test:
	python3 scripts/quality.py test
smoke:
	python3 scripts/quality.py smoke
coverage:
	python3 scripts/quality.py coverage
verify:
	python3 scripts/quality.py verify
hooks:
	python3 scripts/quality.py fmt-check
build:
	mkdir -p dist
	CGO_ENABLED=0 go build -trimpath -o dist/monitor ./cmd/monitor

linux: build
	mkdir -p dist
	CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -trimpath -o dist/monitor-linux-amd64 ./cmd/monitor
	CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go build -trimpath -o dist/monitor-linux-arm64 ./cmd/monitor

probe: build
	./bin/monitor check-config --probe

install-hooks:
	git config core.hooksPath .githooks
	chmod +x .githooks/*
	@echo "已启用 .githooks（pre-commit / pre-push 会先串接本机全局 hook）"

RACE_SDK := $(shell if [ "$$(uname -s)" = Darwin ] && [ -z "$$SDKROOT" ] && ! printf 'int main(void){return 0;}\n' | cc -x c - -o /dev/null >/dev/null 2>&1; then xcrun --sdk macosx --show-sdk-path 2>/dev/null; fi)

test-all:
	CGO_ENABLED=0 go test -count=1 ./...
	@race_sdk="$(value SDKROOT)"; if [ -z "$$race_sdk" ]; then race_sdk="$(RACE_SDK)"; fi; if [ -n "$$race_sdk" ]; then export SDKROOT="$$race_sdk"; fi; go test -race -count=1 ./...
	CGO_ENABLED=0 go vet ./...
