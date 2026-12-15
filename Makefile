.PHONY: build lint test test-race coverage plugins-check

LDFLAGS := -ldflags="$(shell . ./packaging/release-env.sh && printf '%s' "$$LDFLAGS")"

build:
	CGO_ENABLED=0 go build $(LDFLAGS) ./cmd/monbooru

lint:
	golangci-lint run

test:
	go test -timeout 30m ./...

test-race:
	go test -race -timeout 30m ./...

coverage:
	go test -timeout 30m -coverpkg=./... -coverprofile=coverage.out $(shell go list ./... | grep -v '/cmd/')
	go tool cover -html=coverage.out -o coverage.html

MONBOORU_PLUGINS ?= ../monbooru-plugins
REGISTRY_REF ?= refs/heads/main
REGISTRY := internal/registry/plugins
REGISTRY_PATHS := plugins themes/light ':(exclude)themes/light/LICENSE' ':(exclude)themes/light/theme.json'

plugins-check:
	@tmp=$$(mktemp -d); git -C $(MONBOORU_PLUGINS) archive -o $$tmp/r.tar $(REGISTRY_REF) $(REGISTRY_PATHS) && mkdir $$tmp/r && tar -x -C $$tmp/r -f $$tmp/r.tar && diff -r $$tmp/r $(REGISTRY); s=$$?; rm -rf $$tmp; exit $$s
