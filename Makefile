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
