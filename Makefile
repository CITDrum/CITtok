VERSION ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)
LDFLAGS := -s -w -X main.version=$(VERSION)

.PHONY: build run test vet release clean

build:
	CGO_ENABLED=0 go build -trimpath -ldflags "$(LDFLAGS)" -o bin/cittok ./cmd/cittok

run: build
	mkdir -p ./data
	CITTOK_DATA_DIR=./data ./bin/cittok -config deploy/cittok.toml serve

test:
	go test ./...

vet:
	go vet ./...

release:
	GOOS=linux GOARCH=amd64 CGO_ENABLED=0 go build -trimpath -ldflags "$(LDFLAGS)" -o dist/cittok-linux-amd64 ./cmd/cittok
	GOOS=linux GOARCH=arm64 CGO_ENABLED=0 go build -trimpath -ldflags "$(LDFLAGS)" -o dist/cittok-linux-arm64 ./cmd/cittok

clean:
	rm -rf bin dist
