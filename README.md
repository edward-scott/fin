# Fin — A Literate Personal Finance Application

**Fin** is a local-first UK personal finance web application written in **Go** using **literate programming** (`lmt`), **SQLite**, **`quicktemplate`**, **Datastar** with **Brotli** compression, **UI5 Web Components** (with virtualized tables), and **Google Chart Web Components**.

Every line of production Go code, SQL schema, compiled HTML template, frontend JavaScript/CSS, `Makefile`, `Dockerfile`, and test suite in this repository is tangled directly from the narrative Markdown chapters in [`docs/`](docs/) using [`lmt`](lmt/).

Beyond tracking real personal finances, Fin serves as a worked case study in **literate programming for LLM-assisted software development**: by keeping architectural intent, domain invariants, diagrams, and executable code in a single canonical narrative, both human readers and AI coding assistants share the exact same source of truth—preventing documentation drift and turning code changes into reviewable technical prose.

---

## Key Capabilities

- **Bank & Card CSV Importer (UK GBP)**: Auto-detects and imports **Lloyds Bank UK** current-account CSV exports (8-column format), **Barclays Bank UK** current-account CSV exports (standard 6-column and split `Money out` / `Money in` layouts), and **American Express UK** CSV exports (both basic and extended layouts), handling UTF-8 BOMs, CRLF endings, Excel apostrophes, Barclays memo whitespace & sign inversion, and Amex sign conventions.
- **Occurrence-Indexed Deduplication**: Re-importing overlapping statement ranges safely skips duplicates while still preserving legitimate identical same-day purchases (such as two identical coffees on the same day).
- **Hierarchical Category Tree**: Organize expenses in an arbitrary parent/child tree (for example, `Food > Groceries`, `Food > Dining Out`, `Household > Utilities > Electricity`, `Car Expenses > Fuel`) with cycle-safe reparenting.
- **Flexible Categorization & Ledger Tools**:
  - Inline manual categorization per transaction, sortable by **Date** or **Amount**.
  - **Multi-category splits** (divide a single supermarket receipt across `Food > Groceries` and `Household > Supplies`, validated transactionally to the exact penny).
  - **Keyword and Regular-Expression Auto-Categorization Rules** evaluated automatically on import and on demand.
  - **Transfer / Ignore Flag** to exclude inter-account transfers (such as paying an Amex statement from a Lloyds current account) from spending totals and charts.
- **Tabulated Reporting & Interactive Charts**: Recursive category tree roll-ups (direct and subtree totals), virtualized itemized per-category cost tables, and **Google Chart Web Components** (Category Donut/Pie breakdown with drill-down and Monthly Spend vs. Credits Column trend).
- **Server-Driven Hypermedia with Datastar, `quicktemplate` & Brotli**: Standard UI actions regenerate the application shell using compiled, zero-reflection `quicktemplate` views ("fat morph") streamed over **Brotli-compressed** Datastar SSE (`Content-Encoding: br`), while large tables combine **UI5's `<ui5-table-virtualizer>`** with targeted range patches to maintain constant **O(1)** DOM size even across thousands of transactions.
- **Self-Contained Packaging**: Following Datastar's frontend packaging pattern, Datastar v1, tree-shaken UI5 Web Components, and `<google-chart>` are bundled via `esbuild` and embedded into the Go binary using `//go:embed`.

---

## System Architecture

```mermaid
flowchart LR
    subgraph Literate["Literate Source (Canonical Prose + Code)"]
        C1["docs/01-Architecture.md"]
        C2["docs/02-Domain-and-Database.md"]
        C3["docs/03-CSV-Import.md"]
        C4["docs/04-Categorization-and-Reporting.md"]
        C5["docs/05-Web-Server-and-Datastar.md"]
        C6["docs/06-Frontend-UI-and-Packaging.md"]
        C7["docs/07-Application-Entry-and-Tests.md"]
    end

    Literate -->|"./lmt/lmt (Tangle)"| Src["Go, SQL, .qtpl, web/, Makefile"]
    Literate -->|"mdBook (Weave)"| Book["HTML / PDF Book"]
    Src -->|"go tool qtc"| Qtc["*.qtpl.go"]
    Src -->|"esbuild"| Dist["internal/static/dist/"]
    Src -->|"go build (//go:embed)"| Bin["./fin"]
    Qtc --> Bin
    Dist --> Bin

    Browser["Browser (UI5 + google-chart + Datastar)"] <-->|"HTML & SSE (Brotli br)"| Bin
    Bin <--> DB[("SQLite (fin.db)")]
```

---

## Table of Contents (Reading Order)

Read the chapters sequentially like a book. The same order is passed to `lmt` when tangling the source tree:

| Chapter | Document | What It Covers & Tangles |
| :---: | :--- | :--- |
| **1** | [Architecture & Build System](docs/01-Architecture.md) | Literate programming in LLM-assisted development, `lmt` tangle/weave workflow, Datastar + Brotli architecture, integer-pence accounting, `Makefile`, `Dockerfile` |
| **2** | [Domain Model & SQLite Persistence](docs/02-Domain-and-Database.md) | Domain structs, backend-agnostic `Store` interface, ER diagram, SQLite schema, cycle-safe category tree CRUD, unified allocation model for splits, deterministic sorting & window queries |
| **3** | [CSV Import Engine](docs/03-CSV-Import.md) | Lloyds Bank UK, Barclays Bank UK & Amex UK CSV formats, auto-detection, sign normalization, occurrence-indexed SHA-256 deduplication, sample CSV fixtures |
| **4** | [Categorization Rules & Reporting](docs/04-Categorization-and-Reporting.md) | Priority-ordered keyword/regex rule engine, recursive tree roll-ups, per-item category tabulation, Google Charts data serializers |
| **5** | [Web Server, Datastar & Brotli](docs/05-Web-Server-and-Datastar.md) | Datastar primer (signals, attributes, SSE morphing), Brotli HTTP middleware, two-tier full-page & virtualized range handlers |
| **6** | [Frontend UI & Asset Packaging](docs/06-Frontend-UI-and-Packaging.md) | Why UI5 Web Components, Datastar-style `esbuild` + `//go:embed` pipeline, `ui5-bridge.js`, `<ui5-table-virtualizer>`, `<google-chart>`, SAP Horizon styling, compiled `quicktemplate` views |
| **7** | [Application Entry Point & Test Suite](docs/07-Application-Entry-and-Tests.md) | CLI entry point (`cmd/fin/main.go`), startup/shutdown lifecycle, and automated verification suites for storage, CSV import, reporting, Brotli, and Datastar SSE |

---

## Quick Start

### Prerequisites

- **Go** (`go1.22+` with `GOTOOLCHAIN=auto` or `go1.24+`)
- **Node.js & npm** (used once during `make assets` to fetch & bundle UI5 Web Components, `<google-chart>`, and Datastar via `esbuild`)
- **`lmt`** (already built in `./lmt/lmt`; rebuild anytime with `cd lmt && go build`)

### Build & Run

```bash
# 1. Tangle all source files from the literate Markdown chapters
make tangle

# 2. Bundle Datastar, UI5 Web Components, and Google Chart Web Component via esbuild
make assets

# 3. Compile quicktemplate views (qtc) and build the self-contained Go binary
make build

# 4. Run static analysis and automated tests (with race detector)
make test

# 5. Start the web server (default: http://127.0.0.1:8080, DB: ./fin.db)
./fin
```

Once running, open **http://127.0.0.1:8080** in your browser. Visit the **Import CSV** tab to upload your Lloyds Bank, Barclays Bank, or American Express CSV exports—or click **Load Sample UK Statements** to explore the category tree, splits, rules, itemized cost tables, and Google Charts immediately.
