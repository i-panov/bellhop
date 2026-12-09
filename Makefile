GO ?= go
CONFIG ?= /etc/bellhop/config.yaml
GOLANGCI_VERSION ?= v2.14.0
GOVULNCHECK_VERSION ?= v1.10.0
GOBIN ?= $(shell $(GO) env GOPATH)/bin
GOLANGCI ?= $(GOBIN)/golangci-lint
GOVULNCHECK ?= $(GOBIN)/govulncheck

.PHONY: build test lint lint-install vuln vuln-install fmt run clean web web-lint web-test dead-code size

web:
	@if [ ! -d web/node_modules ]; then cd web && npm ci; fi
	cd web && npm run build

web-lint:
	cd web && npm run lint

web-test:
	cd web && npm test -- --run

dead-code:
	cd web && npm run deadcode

size:
	cd web && npm run size

build: web
	CGO_ENABLED=0 $(GO) build -trimpath \
		-ldflags="-s -w -X bellhop/internal/version.Version=$$(git describe --tags --abbrev=0 2>/dev/null || echo dev) -X bellhop/internal/version.Commit=$$(git rev-parse --short HEAD 2>/dev/null || echo none)" \
		-o bin/bellhop ./cmd/bellhop

test: web
	$(GO) test -race -count=1 ./...
	cd web && npm test -- --run

lint: lint-install web-lint
	$(GOLANGCI) run ./...

fmt:
	$(GOLANGCI) fmt ./...

lint-install:
	@test -x $(GOLANGCI) || GOBIN=$(GOBIN) $(GO) install github.com/golangci/golangci-lint/v2/cmd/golangci-lint@$(GOLANGCI_VERSION)

vuln: vuln-install
	$(GOVULNCHECK) ./...

vuln-install:
	@test -x $(GOVULNCHECK) || GOBIN=$(GOBIN) $(GO) install golang.org/x/vuln/cmd/govulncheck@$(GOVULNCHECK_VERSION)

run:
	$(GO) run ./cmd/bellhop serve --config $(CONFIG)

clean:
	rm -rf bin internal/webui/dist
