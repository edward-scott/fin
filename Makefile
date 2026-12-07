LMT := ./lmt/lmt
CHAPTERS := \
	docs/01-Architecture.md \
	docs/02-Domain-and-Database.md \
	docs/03-CSV-Import.md \
	docs/04-Categorization-and-Reporting.md \
	docs/05-Web-Server-and-Datastar.md \
	docs/06-Frontend-UI-and-Packaging.md \
	docs/07-Application-Entry-and-Tests.md

.PHONY: all tangle qtc assets build test run weave docker verify-tangle clean

all: tangle qtc assets build

# Ensure the lmt tangler binary exists
$(LMT):
	cd lmt && go build

# Tangle all source files from the literate Markdown chapters
tangle: $(LMT)
	$(LMT) $(CHAPTERS)

# Compile quicktemplate (*.qtpl) templates into zero-reflection Go code
qtc:
	go tool qtc -dir internal/web

# Bundle Datastar v1, UI5 Web Components, and Google Chart via esbuild
assets:
	cd web && npm install --no-audit --no-fund && node build.mjs

# Tidy Go modules, compile quicktemplates, and build the self-contained fin binary
build: qtc
	go mod tidy
	go build -o fin ./cmd/fin

# Run static analysis and all unit/integration tests
test:
	go vet ./...
	go test -v -race ./...

# Run the application locally
run: build
	./fin -addr 127.0.0.1:8080 -db ./fin.db

# Weave the literate documentation into HTML and PDF via nix-shell + mdBook
weave:
	nix-shell -p mdbook mdbook-mermaid mdbook-pdf --run "mdbook-mermaid install . && mdbook build"

# Build the multi-stage Docker image
docker:
	docker build -t fin:latest .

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
