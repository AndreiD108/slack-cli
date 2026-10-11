BIN_NAME := slack-cli
BIN_DIR := $(CURDIR)/bin
BIN := $(BIN_DIR)/$(BIN_NAME)
VERSION ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)
LDFLAGS := -X main.version=$(VERSION)
SMOKE_ENV ?= $(HOME)/.config/slack-cli-smoke/env
GOTESTSUM := gotestsum --format pkgname-and-test-fails

.PHONY: help build test test-install test-integration test-smoke lint fmt vet

help:
	@echo "Targets:"
	@echo "  build             Build $(BIN) (version $(VERSION))"
	@echo "  test              Unit lane: no network, no live Slack"
	@echo "  test-install      Install script shell tests: temp HOME, stubbed go/systemctl/launchctl"
	@echo "  test-integration  Integration lane (build tag integration): local fake servers only"
	@echo "  test-smoke        Smoke lane (build tag smoke): live SmokeWorkspace, credentials from $(SMOKE_ENV)"
	@echo "  lint              Format check + golangci-lint"
	@echo "  fmt               Apply gofumpt/goimports via golangci-lint"
	@echo "  vet               go vet"

build:
	@mkdir -p "$(BIN_DIR)"
	CGO_ENABLED=0 go build -trimpath -mod=vendor -ldflags "$(LDFLAGS)" -o "$(BIN)" ./cmd/slack-cli

test:
	$(GOTESTSUM) ./...

test-install:
	bash scripts/install/test/install_test.sh
	bash scripts/install/test/binary_test.sh

test-integration:
	$(GOTESTSUM) -- -tags=integration ./...

test-smoke:
	@test -r "$(SMOKE_ENV)" || { echo "smoke credentials file $(SMOKE_ENV) is missing; create it (mode 600) exporting SLACK_CLI_SMOKE_XOXD, SLACK_CLI_SMOKE_CONSENT, SLACK_CLI_SMOKE_WORKSPACE" >&2; exit 1; }
	. "$(SMOKE_ENV)" && gotestsum --format testname -- -tags=smoke -count=1 -timeout=60m ./test/smoke/...

lint:
	golangci-lint fmt --diff ./...
	golangci-lint run ./...

fmt:
	golangci-lint fmt ./...

vet:
	go vet ./...
