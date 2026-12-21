.PHONY: build lint test test-race coverage

LDFLAGS := -ldflags="$(shell . ./packaging/release-env.sh && printf '%s' "$$LDFLAGS")"

build:
	CGO_ENABLED=0 go build $(LDFLAGS) ./cmd/monbooru

.PHONY: run dump-schema

RUNDIR := "run-monbooru"

run:
	mkdir -p $(RUNDIR)
	cd $(RUNDIR) && go run $(LDFLAGS) ../cmd/monbooru

dump-schema:
	@go run ./cmd/sql-schema-dump

lint:
	golangci-lint run

test:
	go test -timeout 30m ./...

test-race:
	go test -race -timeout 60m ./...

coverage:
	go test -timeout 30m -coverpkg=./... -coverprofile=coverage.out $(shell go list ./... | grep -v '/cmd/')
	go tool cover -html=coverage.out -o coverage.html

