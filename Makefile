.PHONY: test build linux probe

test:
	go test ./...

build:
	mkdir -p dist
	CGO_ENABLED=0 go build -o dist/monitor ./cmd/monitor

linux: build
	mkdir -p dist
	CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -o dist/monitor-linux-amd64 ./cmd/monitor
	CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go build -o dist/monitor-linux-arm64 ./cmd/monitor

probe: build
	./bin/monitor check-config --probe

.PHONY: install-hooks fmt lint test-all

install-hooks:
	git config core.hooksPath .githooks
	chmod +x .githooks/*
	@echo "已启用 .githooks（pre-commit / pre-push 会先串接本机全局 hook）"

fmt:
	gofmt -w .

lint:
	@unformatted=$$(gofmt -l .); if [ -n "$$unformatted" ]; then echo "以下文件未 gofmt:"; echo "$$unformatted"; exit 1; fi
	CGO_ENABLED=0 go vet ./...
	@echo "lint ok"

test-all:
	CGO_ENABLED=0 go test -count=1 ./...
	go test -race -count=1 ./...
	CGO_ENABLED=0 go vet ./...
