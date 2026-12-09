.PHONY: build lint test test-race coverage run run-and-reload dump-schema refresh-final-schema

LDFLAGS := -ldflags="$(shell . ./packaging/release-env.sh && printf '%s' "$$LDFLAGS")"
RUNDIR := "run-monbooru"


build:
	CGO_ENABLED=0 go build $(LDFLAGS) ./cmd/monbooru

run:
	mkdir -p $(RUNDIR)
	cd $(RUNDIR) && go run $(LDFLAGS) ../cmd/monbooru

run-and-reload:
	find . -regex '.*\.\(go\|mod\|sum\|toml\|yaml\|sql\|html\|css\|js\|json)$$' | \
		entr -r make run

lint:
	golangci-lint run

test:
	go test -timeout 30m ./...

test-race:
	go test -race -timeout 30m ./...

coverage:
	go test -timeout 30m -coverpkg=./... -coverprofile=coverage.out $(shell go list ./... | grep -v '/cmd/')
	go tool cover -html=coverage.out -o coverage.html


dump-schema:
	@echo '-----------------------------------------------'
	@echo '-- THIS FILE IS FOR REFERENCE PURPOSES ONLY. --'
	@echo '-- GENERATED FROM `./base-schema.sql`        --'
	@echo '-- AND RUNNING db.Bootstrap                  --'
	@echo '-----------------------------------------------'
	@go run $(LDFLAGS) ./cmd/sql-schema-dump | \
		go run github.com/wasilibs/go-sql-formatter/cmd/sql-formatter@latest \
		  --config .sql-formatter.json 
