[Contents](../README.md) | [Next: Domain Model & SQLite Persistence →](02-Domain-and-Database.md)

# Chapter 1: Architecture & Build System

## 1.1 Literate Programming in the Era of LLM-Assisted Development

In Donald Knuth's *literate programming* paradigm, a program is authored primarily as a work of human-readable technical prose, with executable source code woven into the exposition where each concept is introduced. Rather than organizing code solely to satisfy a compiler's linear ordering or scattering design rationale across forgotten wikis and pull-request comments, we organize our chapters around the domain problems we are solving: persistence, bank statement parsing, hierarchical cost aggregation, server-driven hypermedia, and enterprise UI composition.

Historically, literate programming saw limited mainstream adoption because maintaining rich prose alongside rapidly changing code felt labor-intensive for solo engineers. **Large Language Models (LLMs) invert that cost-benefit equation completely—making literate programming one of the highest-leverage workflows available for AI-assisted software engineering:**

1. **A Single Canonical Context Prevents Drift**: In conventional repositories, documentation rots within weeks while the real constraints live only in developers' heads. When an LLM is asked to add a feature to a conventional codebase, it must guess *why* a quirk exists by grepping dozens of files. In a literate repository like Fin, the *why* sits directly above the *how*: integer-pence accounting rules, Barclays sign inversion, deterministic SQL tiebreakers for virtual scrolling, and the `ui5-bridge.js` attribute-removal workaround are all explained inline right next to the exact code that implements them.
2. **Design-First Human Review**: LLMs can produce hundreds of lines of plausible code in seconds, shifting the human bottleneck from *typing* to *understanding and verifying*. Requiring every change to live inside a coherent narrative chapter forces both human and model to articulate invariants, edge cases, and architecture clearly before code lands. Reviewing a diff becomes reading an updated specification rather than reverse-engineering opaque code churn.
3. **Coherent Cross-Layer Changes**: A single user-facing feature in Fin—such as adding Date/Amount sorting or adopting `<ui5-table-virtualizer>`—touches SQLite queries (Chapter 2), Go HTTP handlers and Datastar signals (Chapter 5), compiled HTML templates and CSS/JS (Chapter 6), and integration tests (Chapter 7). Because the chapters form a linear book, both humans and LLMs can trace the full end-to-end story in reading order without losing the thread.
4. **Mechanically Verified Prose**: Prose alone can still mislead if it is detached from compilation. Our build pipeline ties the narrative directly to reality: `make verify-tangle` extracts every code block deterministically with zero warnings, `go tool qtc` compiles templates into strongly typed Go, `esbuild` bundles frontend components, and `go test -race ./...` verifies behavior. If a chapter's code does not compile or breaks an invariant, the build fails immediately—with `//line` directives pointing straight back to the exact Markdown chapter and line number.

### Dual Pipeline: Tangle to Code, Weave to Book

We use **`lmt`** (*Literate Markdown Tangle*, built in `lmt/lmt`) as our tangler and **`mdBook`** (with `mdbook-mermaid` and `mdbook-pdf`) to weave the same Markdown chapters into a readable HTML site or PDF book:

```mermaid
flowchart TB
    Docs["Canonical Chapters (docs/01-*.md .. docs/07-*.md)"]

    subgraph Tangle["Executable Build Pipeline (Tangle)"]
        LMT["./lmt/lmt (Tangle with //line directives)"]
        Files["Go, SQL, .qtpl, web/src/*, Makefile, Dockerfile"]
        QTC["go tool qtc (*.qtpl -> *.qtpl.go)"]
        ESB["esbuild (Datastar + UI5 + google-chart -> internal/static/dist/)"]
        GO["go build (//go:embed dist + schema.sql)"]
        BIN["Self-contained ./fin binary"]
    end

    subgraph Weave["Publication Pipeline (Weave)"]
        MDB["mdBook + mdbook-mermaid + mdbook-pdf"]
        PUB["Interactive HTML Book & Printable PDF"]
    end

    Docs --> LMT --> Files
    Files --> QTC --> GO
    Files --> ESB --> GO
    Files --> GO --> BIN
    Docs --> MDB --> PUB
```

In `lmt`:

- Fenced code blocks annotated with a language and a file path (for example, `` ```go cmd/fin/main.go ``) emit files directly on disk.
- Fenced code blocks annotated with a quoted name (for example, `` ```go "macro name" ``) define reusable named macros that can be referenced anywhere via `<<<macro name>>>`. This lets us present a high-level skeleton first (like `server.go`'s router or `app.qtpl`'s page shell) and unpack each subsystem in its own dedicated prose section.
- Appending `+=` extends an existing file or macro block across sections.
- For Go files, `lmt` automatically inserts `//line` directives pointing back to the originating Markdown chapter and line number, so compiler diagnostics and runtime stack traces reference the literate document directly.

Every chapter in `docs/` is canonical. Editing a generated Go, SQL, `.qtpl`, or JavaScript file directly would drift from the document; instead, all changes belong in the Markdown chapters, followed by `make tangle`.

---

## 1.2 Core Architectural Decisions

### Exact Integer-Pence Accounting

Floating-point numbers (`float64`) cannot represent base-10 decimals like `£0.10` or `£19.99` exactly. Accumulating hundreds of transactions in binary floating point leads to penny-off rounding drift—especially fatal when validating that split allocations equal a transaction total.

Therefore, **Fin stores and computes every monetary amount as signed 64-bit integer pence (`int64`)**:

- **Positive (`> 0`)**: an expense or outflow (a Lloyds *Debit Amount*, a negative Barclays *Amount* / *Money out*, or a positive American Express purchase).
- **Negative (`< 0`)**: an inflow, refund, or credit (a Lloyds *Credit Amount*, a positive Barclays *Amount* / *Money in*, or a negative American Express refund/payment).

This convention has a natural algebraic consequence: if you spend `£50.00` (`+5000`) on clothes and return an item for `£15.00` (`-1500`) in the same category, the category's net cost is simply `SUM(amount_pence) = 3500` (`£35.00`). Floating-point conversion occurs *only* at the outermost boundary when serializing numbers for Google Charts.

### Storage Abstraction ("Initially SQLite")

While Fin ships with **SQLite** (via the pure-Go `modernc.org/sqlite` driver so there is no CGO requirement), all business logic and HTTP handlers depend exclusively on the `store.Store` interface defined in Chapter 2. Replacing SQLite with PostgreSQL or another relational store later requires implementing that single interface without touching the importer, reporting engine, or web server.

### Server-Driven Hypermedia: Datastar, `quicktemplate` & Brotli

Modern single-page applications (SPAs) routinely duplicate state management, validation, formatting, and data models across backend and frontend—often introducing hundreds of kilobytes of client-side routing, caching, and JSON-mapping boilerplate. **Datastar** eliminates this split by treating the Go server as the single source of truth for both data and HTML rendering (Chapter 5 explains Datastar in detail from first principles).

Fin pairs Datastar with two complementary techniques:

1. **Full-Page "Fat Morph" for State-Changing Actions**: When a user switches tabs, adjusts a filter, edits a category, saves a split, or clicks Transfer, the server recomputes the view model, renders the entire `<div id="app">...</div>` container with compiled zero-reflection **`quicktemplate`** Go code, and streams it over a **Brotli-compressed** (`Content-Encoding: br`) Server-Sent Events (SSE) response. Because Brotli compresses repetitive HTML by 10×–40× (a ~125 KB HTML payload shrinks to ~4.7 KB on the wire), regenerating the entire page is fast and guarantees that KPI cards, tables, uncategorized badges, category trees, and Google Charts are **never out of sync**.
2. **Targeted Virtualized Range Morphs for Large Ledgers**: For tables with hundreds or thousands of rows (`#tbl-transactions` and `#tbl-dashboard-items`), UI5's `<ui5-table-virtualizer>` fires a `range-change` event as the user scrolls. The server queries only the visible ~24–32 row slice via SQL `LIMIT`/`OFFSET` and streams a targeted SSE patch that morphs `#tbl-transactions` in place—keeping browser DOM size **O(1)** even as the underlying ledger grows to tens of thousands of entries.

```mermaid
sequenceDiagram
    participant B as Browser (UI5, Google Charts, Datastar)
    participant S as Go Server (quicktemplate, Brotli, SSE)
    participant DB as SQLite Store

    B->>S: GET / (Accept-Encoding: br)
    S->>DB: Query accounts, categories, report, initial window
    S-->>B: Full HTML document (Content-Encoding: br)

    Note over B,S: Standard mutation or filter change (Fat Morph)
    B->>S: POST /transactions/42/category (Datastar JSON signals)
    S->>DB: Update allocation in SQLite
    S->>DB: Recompute view state, tree totals and chart JSON
    S-->>B: SSE datastar-patch-elements (app) and patch-signals (br)
    Note over B: Idiomorph diffs live DOM in place - scroll and focus preserved

    Note over B,S: Scrolling a 1,000+ row ledger (Targeted Virtualizer Patch)
    B->>S: GET /transactions/range?first=500&last=518 (signals)
    S->>DB: COUNT(*) and SELECT ... LIMIT 26 OFFSET 496
    S-->>B: SSE datastar-patch-elements (tbl-transactions) and range signals (br)
    Note over B: Existing UI5 row slots recycle in place and spacer shifts via translateY
```

### How the Five Application Views Fit Together

Although Fin runs as a single Go binary serving one HTML shell (`<div id="app">`), the active `$tab` signal switches smoothly across five focused workspaces:

- **Dashboard & Reports (`dashboard`)**: KPI summary cards (Total Spending, Credits & Income, Uncategorized, Transfers Excluded), a drill-down Category Donut chart, a Monthly Spending vs. Credits column chart, a clickable hierarchical Category Tree Totals table, and a virtualized Itemized Costs table.
- **Transactions Ledger (`transactions`)**: Full-height virtualized table of bank and card transactions with Date/Amount sorting, live description search, Uncategorized/Transfer filters, inline category dropdowns, Transfer toggles, and an inline multi-category Split Editor.
- **Categories (`categories`)**: Create, rename, re-parent (with cycle protection), recolor, and safely delete nodes in the spending hierarchy.
- **Rules (`rules`)**: Author priority-ordered keyword or regex auto-categorization and transfer-detection rules, and run them in batch over uncategorized transactions.
- **Import CSV (`import`)**: Upload Lloyds, Barclays, or American Express UK CSV statements—or load bundled sample UK statements in one click to explore the full app immediately.

### Frontend Asset Packaging (Datastar Approach)

Following Datastar's asset-packaging convention, we avoid fragile runtime CDN import-map waterfalls for UI5 Web Components. Instead, we manage frontend dependencies cleanly in `web/package.json`, bundle Datastar v1, tree-shaken UI5 Web Components, and `@google-web-components/google-chart` into minified static artifacts using **`esbuild`**, and embed the resulting `internal/static/dist/` directory straight into the Go binary with `//go:embed`. At runtime, the Go binary serves everything itself (with Brotli compression). Note that `<google-chart>` loads Google's visualization renderer from `gstatic.com/charts/loader.js` in the browser per Google Charts' runtime architecture.

---

## 1.3 Repository Layout

Once tangled and built, the workspace has the following structure:

```text
fin/
├── README.md                              # Master index & quickstart
├── Makefile                               # Tangle, asset bundle, build, test, verify
├── go.mod / go.sum                        # Go module definition
├── lmt/                                   # Literate Markdown Tangler binary & source
├── docs/                                  # Canonical literate programming chapters
│   ├── 01-Architecture.md
│   ├── 02-Domain-and-Database.md
│   ├── 03-CSV-Import.md
│   ├── 04-Categorization-and-Reporting.md
│   ├── 05-Web-Server-and-Datastar.md
│   ├── 06-Frontend-UI-and-Packaging.md
│   └── 07-Application-Entry-and-Tests.md
├── cmd/fin/main.go                        # CLI entry point
├── internal/
│   ├── store/                             # Domain types, Store interface, SQLite impl
│   ├── importer/                          # Lloyds, Barclays & Amex CSV parsers + dedup
│   ├── rules/                             # Keyword & regex auto-categorization engine
│   ├── report/                            # Tree roll-up, itemized tables, chart JSON
│   ├── static/                            # //go:embed dist/ assets
│   └── web/                               # Brotli middleware, Datastar SSE, quicktemplate views
├── web/                                   # package.json, esbuild script, UI5/Chart entrypoint
└── testdata/                              # Sample Lloyds, Barclays & Amex UK CSV files
```

---

## 1.4 Build Automation (`Makefile`)

The `Makefile` coordinates our build stages—**tangle** (`lmt`), **qtc** (`quicktemplate` code generation), **assets** (`esbuild`), and **compile** (`go build`)—along with a reproducibility target (`verify-tangle`) that confirms running `lmt` produces zero warnings and identical source files.

```makefile Makefile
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
```

---

## 1.5 Ignore Rules (`.gitignore`)

Compiled binaries, local SQLite databases, `node_modules`, and generated frontend bundles should remain untracked so the repository stays focused on the canonical literate documents and reproducible outputs.

```text .gitignore
# Compiled binary
/fin

# Local lmt tool checkout (managed separately)
/lmt/

# Woven mdBook output (HTML & PDF)
/book/
/mermaid.min.js
/mermaid-init.js

# Local SQLite database files
*.db
*.db-shm
*.db-wal

# Frontend dependencies and build output
web/node_modules/
web/vendor/
internal/static/dist/
```

---

## 1.6 Container Packaging (`Dockerfile` & `.dockerignore`)

Because Fin uses pure-Go SQLite (`modernc.org/sqlite`, requiring no CGO) and embeds all bundled frontend assets via `//go:embed`, a three-stage `Dockerfile` builds a lean, non-root container image:

1. **Stage 1 (`assets`)**: Installs UI5 Web Components, `<google-chart>`, and `esbuild`, downloads Datastar `v1.0.5`, and outputs the minified ES bundle into `internal/static/dist/`.
2. **Stage 2 (`builder`)**: Compiles a static `CGO_ENABLED=0` Go binary (`-ldflags="-s -w"`) with the bundled frontend assets embedded directly inside.
3. **Stage 3 (runtime)**: Minimal Alpine Linux image running as a non-root `fin` user, listening on `0.0.0.0:8080`, storing the SQLite database in the `/data` volume, and bundling `testdata/` so sample statements remain available for evaluation.

```dockerfile Dockerfile
# Stage 1: Bundle Datastar v1, UI5 Web Components, and Google Chart via esbuild
FROM node:20-alpine AS assets
WORKDIR /src/web
COPY web/package.json web/package-lock.json ./
RUN npm ci --no-audit --no-fund
COPY web/build.mjs ./
COPY web/src ./src
RUN node build.mjs

# Stage 2: Build static self-contained Go binary with embedded assets
FROM golang:1.26-alpine AS builder
WORKDIR /src
ENV CGO_ENABLED=0 GOTOOLCHAIN=auto
COPY go.mod go.sum ./
RUN go mod download
COPY cmd ./cmd
COPY internal ./internal
COPY --from=assets /src/internal/static/dist ./internal/static/dist
RUN go tool qtc -dir internal/web && go build -trimpath -ldflags="-s -w" -o /out/fin ./cmd/fin

# Stage 3: Minimal non-root runtime image
FROM alpine:3.21
RUN apk add --no-cache ca-certificates tzdata \
 && addgroup -S fin && adduser -S -G fin fin \
 && mkdir -p /data /app/testdata \
 && chown -R fin:fin /data /app

COPY --from=builder /out/fin /usr/local/bin/fin
COPY --chown=fin:fin testdata /app/testdata

USER fin
WORKDIR /app
EXPOSE 8080
VOLUME ["/data"]

ENTRYPOINT ["/usr/local/bin/fin"]
CMD ["-addr", "0.0.0.0:8080", "-db", "/data/fin.db", "-samples", "/app/testdata"]
```

```text .dockerignore
.git
lmt/
book/
fin
*.db
*.db-shm
*.db-wal
*.png
mermaid.min.js
mermaid-init.js
web/node_modules/
web/vendor/
internal/static/dist/
```

---

[Contents](../README.md) | [Next: Domain Model & SQLite Persistence →](02-Domain-and-Database.md)
