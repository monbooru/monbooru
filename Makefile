.PHONY: build lint test test-race coverage

LDFLAGS := -ldflags="$(shell . ./packaging/release-env.sh && printf '%s' "$$LDFLAGS")"
TAGS := -tags=$(shell . ./packaging/release-env.sh && printf '%s' "$$TAGS")

build:
	CGO_ENABLED=1 go build $(TAGS) $(LDFLAGS) ./cmd/monbooru

.PHONY: run dump-schema

RUNDIR := "run-monbooru"

run:
	mkdir -p $(RUNDIR)
	cd $(RUNDIR) && go run $(TAGS) $(LDFLAGS) ../cmd/monbooru

dump-schema:
	@go run $(TAGS) ./cmd/sql-schema-dump

lint:
	golangci-lint run

test:
	go test $(TAGS) -timeout 30m ./...

test-race:
	go test $(TAGS) -race -timeout 60m ./...

coverage:
	go test $(TAGS) -timeout 30m -coverpkg=./... -coverprofile=coverage.out $(shell go list ./... | grep -v '/cmd/')
	go tool cover -html=coverage.out -o coverage.html
