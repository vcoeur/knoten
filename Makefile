PYTHONPATH := $(shell pwd)

help: ## Show this help
	@grep -E '^[a-zA-Z_-]+:.*## ' $(MAKEFILE_LIST) | awk 'BEGIN {FS = ":.*## "}; {printf "%-12s %s\n", $$1, $$2}'

install: ## Install dependencies into a uv-managed venv
	uv sync

dev-install: ## Install dev dependencies too
	uv sync --all-groups

run: ## Run the knoten CLI (pass args after --, e.g. make run -- status)
	uv run knoten

sync: ## Incremental sync from the configured remote backend
	uv run knoten sync

sync-full: ## Full export-based rebuild
	uv run knoten sync --full

test: ## Run pytest
	uv run pytest

coverage: ## Run pytest with line-coverage report
	uv run pytest --cov=knoten --cov-report=term-missing --cov-report=html

lint: ## Ruff lint + format check
	uv run ruff check .
	uv run ruff format --check .

format: ## Ruff auto-fix + format
	uv run ruff check --fix .
	uv run ruff format .

tool-install: ## Install `knoten` globally via `uv tool install`
	uv tool install --force .

web: ## Go version: build the web pages, which go-build then embeds. Needs Node
	cd web && npm ci --ignore-scripts && npm run build

web-check: ## Go version: check the format, the types and the logic of the web pages
	cd web && npm run check

web-test: go-build ## Go version: compare the web pages with the real program, also in a headless browser
	cd web && npm run test:server

go-build: ## Go version: build bin/knoten
	CGO_ENABLED=0 go build -buildvcs=false -o bin/knoten \
		-ldflags "-X github.com/vcoeur/knoten/internal/cli.builtVersion=$$(git describe --tags --always --dirty 2>/dev/null)" ./cmd/knoten

go-test: ## Go version: run the tests, with a short data-safety gate
	CGO_ENABLED=0 go test ./...

go-gate: ## Go version: run the full data-safety gate
	CGO_ENABLED=0 KNOTEN_STORE_GATE=full go test -count=1 -timeout 30m -run 'TestGate' -v ./internal/store
	CGO_ENABLED=0 KNOTEN_NOTES_GATE=full go test -count=1 -timeout 30m -run 'TestRandomChanges|TestTwoProcesses|TestSpeed|TestAgentsSeeTheSame|TestMarkdownIsReadLike' -v ./internal/notes
	CGO_ENABLED=0 KNOTEN_MERGE_GATE=full go test -count=1 -timeout 30m ./internal/merge
	CGO_ENABLED=0 KNOTEN_SYNC_GATE=full go test -count=1 -timeout 30m -run 'TestRandomChangesOverHTTP|TestReadableNotesAreAlwaysCounted' -v ./internal/sync

go-lint: ## Go version: check the format and run go vet
	@unformatted=$$(gofmt -l cmd internal release); test -z "$$unformatted" || { echo "run gofmt on: $$unformatted"; exit 1; }
	CGO_ENABLED=0 go vet ./...

go-cross: ## Go version: compile for Windows and macOS
	CGO_ENABLED=0 GOOS=windows GOARCH=amd64 go build -buildvcs=false ./...
	CGO_ENABLED=0 GOOS=darwin GOARCH=arm64 go build -buildvcs=false ./...

go-notices: ## Go version: write the licenses of all libraries into the program. Needs `make web`
	go run ./release/notices

go-wheels: web ## Go version: build the web pages, and the packages for PyPI in dist-go/. Uploads nothing
	python3 release/wheels.py

.PHONY: help install dev-install run sync sync-full test coverage lint format tool-install web web-check web-test go-build go-test go-gate go-lint go-cross go-notices go-wheels
