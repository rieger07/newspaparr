GO ?= $(shell command -v go || echo $(HOME)/.local/go/bin/go)
NODE_BIN ?= $(shell if [ -d "$(HOME)/.nvm/versions/node/v26.15.0/bin" ]; then echo "$(HOME)/.nvm/versions/node/v26.15.0/bin"; else dirname "$$(command -v node)"; fi)
NPM ?= $(NODE_BIN)/npm
BINARY := bin/newspaparr

.PHONY: build-web build test vet dev clean

build-web:
	cd web && PATH="$(NODE_BIN):$$PATH" "$(NPM)" run build

build: build-web
	mkdir -p bin
	CGO_ENABLED=0 "$(GO)" build -trimpath -ldflags="-s -w" -o "$(BINARY)" ./cmd/newspaparr

test:
	"$(GO)" test -race -count=1 ./...

vet:
	"$(GO)" vet ./...

dev:
	"$(GO)" run ./cmd/newspaparr serve

clean:
	rm -rf bin web/dist/*
	touch web/dist/.gitkeep
