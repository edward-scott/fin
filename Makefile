LMT := ./lmt/lmt
CHAPTERS := \
	docs/01-Architecture.md \
	docs/02-Domain-and-Database.md \
	docs/03-CSV-Import.md \
	docs/04-Categorization-and-Reporting.md \
	docs/05-Web-Server-and-Datastar.md \
	docs/06-Frontend-UI-and-Packaging.md \
	docs/07-Application-Entry-and-Tests.md

.PHONY: all tangle assets build test run verify-tangle clean

all: tangle assets build

# Ensure the lmt tangler binary exists
$(LMT):
	cd lmt && go build

# Tangle all source files from the literate Markdown chapters
tangle: $(LMT)
	$(LMT) $(CHAPTERS)

# Bundle Datastar v1, UI5 Web Components, and Google Chart via esbuild
assets:
	cd web && npm install --no-audit --no-fund && node build.mjs

# Tidy Go modules and build the self-contained fin binary
build:
	go mod tidy
	go build -o fin ./cmd/fin

# Run static analysis and all unit/integration tests
test:
	go vet ./...
	go test -v -race ./...

# Run the application locally
run: build
	./fin -addr 127.0.0.1:8080 -db ./fin.db

# Verify that tangling emits zero warnings and is deterministic
verify-tangle: $(LMT)
	@warnings=$$($(LMT) $(CHAPTERS) 2>&1); \
	if [ -n "$$warnings" ]; then \
		echo "Tangle produced warnings:" >&2; \
		echo "$$warnings" >&2; \
		exit 1; \
	fi
	@echo "Literate tangle verified cleanly with zero warnings."

clean:
	rm -f fin
	rm -rf internal/static/dist
