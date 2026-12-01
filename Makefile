VERSION ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)
COMMIT  ?= $(shell git rev-parse --short HEAD 2>/dev/null || echo none)
LDFLAGS := -s -w -X main.version=$(VERSION) -X main.commit=$(COMMIT)

.PHONY: all build test bench e2e lint vet fmt clean

all: vet lint test build

build:
	go build -trimpath -ldflags '$(LDFLAGS)' -o bin/git-why ./cmd/git-why

test:
	go test -race ./...

# Benchmarks for the hotspot replay and the history-walk building blocks (no network).
bench:
	go test -run '^$$' -bench . -benchmem ./internal/hotspots ./internal/history

# Opt-in end-to-end tests against public repositories (network; token for forge cases).
e2e:
	go test -tags e2e -count=1 -timeout 15m -run E2E ./cmd/git-why

vet:
	go vet ./...

lint:
	golangci-lint run ./...

fmt:
	gofmt -s -w .

clean:
	rm -rf bin dist
