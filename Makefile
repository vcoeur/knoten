RUFF := uvx ruff@0.15.10

help: ## Show this help
	@grep -E '^[a-zA-Z_-]+:.*## ' $(MAKEFILE_LIST) | awk 'BEGIN {FS = ":.*## "}; {printf "%-12s %s\n", $$1, $$2}'

lint: ## Check the helper scripts in release/ with ruff
	$(RUFF) check release
	$(RUFF) format --check release

format: ## Correct and format the helper scripts in release/ with ruff
	$(RUFF) check --fix release
	$(RUFF) format release

web: ## Build the web pages, which go-build then embeds. Needs Node
	cd web && npm ci --ignore-scripts && npm run build

web-check: ## Check the format, the types and the logic of the web pages
	cd web && npm run check

web-test: go-build ## Compare the web pages with the real program, also in a headless browser
	cd web && npm run test:server

go-build: ## Build bin/knoten
	CGO_ENABLED=0 go build -buildvcs=false -o bin/knoten \
		-ldflags "-X github.com/vcoeur/knoten/internal/cli.builtVersion=$$(git describe --tags --always --dirty 2>/dev/null)" ./cmd/knoten

go-test: ## Run the tests, with a short data-safety gate
	CGO_ENABLED=0 go test ./...

go-gate: ## Run the full data-safety gate
	CGO_ENABLED=0 KNOTEN_STORE_GATE=full go test -count=1 -timeout 30m -run 'TestGate' -v ./internal/store
	CGO_ENABLED=0 KNOTEN_NOTES_GATE=full go test -count=1 -timeout 30m -run 'TestRandomChanges|TestTwoProcesses|TestSpeed|TestAgentsSeeTheSame|TestMarkdownIsReadLike' -v ./internal/notes
	CGO_ENABLED=0 KNOTEN_MERGE_GATE=full go test -count=1 -timeout 30m ./internal/merge
	CGO_ENABLED=0 KNOTEN_SYNC_GATE=full go test -count=1 -timeout 30m -run 'TestRandomChangesOverHTTP|TestReadableNotesAreAlwaysCounted' -v ./internal/sync

go-lint: ## Check the format and run go vet
	@unformatted=$$(gofmt -l cmd internal release); test -z "$$unformatted" || { echo "run gofmt on: $$unformatted"; exit 1; }
	CGO_ENABLED=0 go vet ./...

go-cross: ## Compile for Windows and macOS
	CGO_ENABLED=0 GOOS=windows GOARCH=amd64 go build -buildvcs=false ./...
	CGO_ENABLED=0 GOOS=darwin GOARCH=arm64 go build -buildvcs=false ./...

go-notices: ## Write the licenses of all libraries into the program. Needs `make web`
	go run ./release/notices

go-wheels: web ## Build the web pages, and the packages for PyPI in dist-go/. Uploads nothing
	python3 release/wheels.py

.PHONY: help lint format web web-check web-test go-build go-test go-gate go-lint go-cross go-notices go-wheels
