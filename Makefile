.PHONY: build lint test test-race coverage run run-and-reload dump-schema refresh-final-schema

LDFLAGS := -ldflags="$(shell . ./packaging/release-env.sh && printf '%s' "$$LDFLAGS")"
RUNDIR := "run-monbooru"
FINAL_SCHEMA := "./internal/db/final-schema.sql"


build:
	CGO_ENABLED=0 go build $(LDFLAGS) ./cmd/monbooru

run:
	mkdir -p $(RUNDIR)
	cd $(RUNDIR) && go run $(LDFLAGS) ../cmd/monbooru

run-and-reload:
	find . -regex '.*\.\(go\|mod\|sum\|toml\)$$' | entr -r make run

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
	@go run $(LDFLAGS) ./cmd/sql-schema-dump

refresh-final-schema:
	@echo '-----------------------------------------------' > $(FINAL_SCHEMA)
	@echo '-- THIS FILE IS FOR REFERENCE PURPOSES ONLY. --' >> $(FINAL_SCHEMA)
	@echo '-- GENERATED FROM `./base-schema.sql`        --' >> $(FINAL_SCHEMA)
	@echo '-- AND RUNNING db.Bootstrap                  --' >> $(FINAL_SCHEMA)
	@echo '-----------------------------------------------' >> $(FINAL_SCHEMA)
	go run $(LDFLAGS) ./cmd/sql-schema-dump >> $(FINAL_SCHEMA)
	@go run github.com/wasilibs/go-sql-formatter/cmd/sql-formatter@latest \
		--config .sql-formatter.json --fix $(FINAL_SCHEMA)
