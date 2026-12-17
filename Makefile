.PHONY: all build build-web build-go test dev dev-go dev-web run clean

BINARY := bin/linkdeck
VERSION ?= dev
LISTEN ?= 127.0.0.1:8080
AIR    := $(shell command -v air 2>/dev/null || echo "$$(go env GOPATH)/bin/air")

all: build

build-web:
	pnpm --dir web install --frozen-lockfile || pnpm --dir web install
	pnpm --dir web build

build-go:
	go build -trimpath -ldflags="-s -w -X linkdeck/internal/version.Version=$(VERSION)" -o $(BINARY) ./cmd/linkdeck

# Production build: compiles Vue 3 frontend into web/dist, then embeds it into the Go binary.
build: build-web build-go

test:
	go test -v -race ./...

# Development mode (frontend Vite HMR on 127.0.0.1:5173)
dev-web:
	pnpm --dir web dev

# Development mode (Go hot-reload via air, proxying Vite static assets)
dev-go:
	LINKDECK_LISTEN_ADDR=$(LISTEN) $(AIR)

# One-command full-stack hot-reload dev mode (Ctrl+C stops both)
dev:
	@echo "Starting LinkDeck dev stack on http://$(LISTEN) (Go hot-reload + Vite HMR)..."
	@trap 'kill 0' EXIT INT TERM; \
	pnpm --dir web dev & \
	LINKDECK_LISTEN_ADDR=$(LISTEN) $(AIR)

# Production local run: single Go binary serving embedded static assets + API + /s/*
run: build
	./$(BINARY) -listen $(LISTEN)

clean:
	rm -rf bin/ tmp/ web/dist/
	mkdir -p web/dist
	printf '<!doctype html><html><body>Build frontend first</body></html>\n' > web/dist/index.html
