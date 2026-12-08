[← Chapter 4: Categorization Rules & Reporting](04-Categorization-and-Reporting.md) | [Contents](../README.md) | [Next: Frontend UI & Asset Packaging →](06-Frontend-UI-and-Packaging.md)

# Chapter 5: Web Server, Datastar & Brotli

This chapter implements the HTTP server that unites our SQLite store, CSV importer, rule engine, and hierarchical reporter with **Datastar v1** and **Brotli compression**.

---

## 5.1 How Datastar Works (A Primer for First-Time Readers)

If you have never used **Datastar** before, think of it as a tiny (~11 KB) hypermedia runtime that replaces the entire client-side SPA stack (React/Vue components, Redux/Zustand stores, client routers, JSON REST serializers, and `fetch()` glue) with **three simple primitives** embedded directly in server-rendered HTML:

1. **Signals (`$name`) — Reactive Client State**:
   Signals are a flat/nested JSON state tree owned by Datastar in the browser, initialized once via `data-signals__ifmissing='{"tab":"dashboard",...}'` on `<div id="app">`. Unlike an SPA store, signals hold **only lightweight UI state** (active tab, filter inputs, sort direction, open split editor rows, and the current virtualizer row window)—never copies of your database tables! Whenever Datastar sends a request to Go, it **automatically attaches the current signals** (as a URL-encoded `?datastar={...}` query parameter on `@get(...)`, or as a JSON request body on `@post(...)`).
2. **Declarative `data-*` Attributes — Behavior in HTML**:
   Instead of writing imperative JavaScript event listeners and `fetch()` calls, HTML elements declare how they react to user input:
   - `data-bind="search"` keeps an `<input>` or `<select>` two-way bound to the `$search` signal.
   - `data-on:click="$tab = 'transactions'; @get('/app')"` mutates a signal and asks the Go server to re-render the page.
   - `data-on:input__debounce.250ms="..."` debounces keystrokes automatically without importing Lodash or writing timer code.
   - `data-on:range-change="..."` listens to custom Web Component events (here, UI5's `<ui5-table-virtualizer>`) with `evt.detail` available inline.
   - `data-on:submit__prevent="@post('/import', {contentType: 'form'})"` submits multipart file uploads asynchronously without a full browser navigation.
   - Automatic **request cancellation**: if a user types rapidly or drags a scrollbar across dozens of rows, Datastar automatically aborts stale in-flight `@get` requests from the same element so out-of-order responses never overwrite newer UI state.
3. **Server-Sent Events (SSE) & Idiomorph DOM Diffing**:
   Every Datastar endpoint responds with `Content-Type: text/event-stream` carrying one or both standard Datastar events:
   - `event: datastar-patch-elements` delivers fresh HTML (either the whole `<div id="app">...</div>` or a targeted component like `<ui5-table id="tbl-transactions">...`). Datastar matches the incoming root `id` against the live page and runs **Idiomorph** to diff and patch only the changed attributes, text nodes, and elements in place—preserving input focus, scroll position, and live Web Component instances.
   - `event: datastar-patch-signals` pushes authoritative signal updates back from Go to the browser (for example, clearing `$newCatName` after saving a category, or confirming the buffered `$txRangeFirst`/`$txRangeLast` window after scrolling).

### What Actually Crosses the Wire?

When a user clicks the *Uncategorized only* checkbox on the Transactions tab, the browser sends a single `GET` request carrying its JSON signals:

```http
GET /app?datastar=%7B%22tab%22%3A%22transactions%22%2C%22uncategorizedOnly%22%3Atrue%2C...%7D HTTP/1.1
Accept-Encoding: br
Datastar-Request: true
```

Go decodes those signals with `datastar.ReadSignals(r, &sig)`, queries SQLite, compiles fresh HTML via `quicktemplate`, and replies with a **Brotli-compressed** SSE stream (shown decompressed below):

```http
HTTP/1.1 200 OK
Content-Type: text/event-stream
Content-Encoding: br

event: datastar-patch-elements
data: elements <div id="app" data-signals__ifmissing="..."><ui5-shellbar ...>...</ui5-shellbar>...</div>

event: datastar-patch-signals
data: signals {"tab":"transactions","uncategorizedOnly":true,"txRangeFirst":0,"txRangeLast":32,...}
```

### Fin's Two-Tier Morph Strategy

Fin combines two complementary Datastar morph patterns so we get **global consistency** for mutations and **O(1) constant DOM performance** for scrolling large ledgers:

```mermaid
flowchart TB
    Act["User Interaction in Browser"]
    Act -->|"Tab switch, filter, sort, split, category/rule edit"| Fat["Full-Page Fat Morph (GET /app or POST /...)"]
    Act -->|"Scroll virtualized table beyond buffer"| Range["Targeted Range Morph (GET /transactions/range or /dashboard/items/range)"]

    Fat --> Q1["buildPageData(): Tab-aware SQLite queries + report (when needed)"]
    Q1 --> T1["Render App(data) via quicktemplate (~4.7 KB Brotli)"]
    T1 --> M1["SSE PatchElements(#app) + PatchSignals(all)"]

    Range --> Q2["Query ONLY buffered LIMIT/OFFSET slice (~24-32 rows)"]
    Q2 --> T2["Render TxTable(data) or DashItemsTable(data) (~2.5 KB Brotli)"]
    T2 --> M2["SSE PatchElements(#tbl-transactions) + PatchSignals(range)"]
```

- **Tier 1 — Full-Page "Fat Morph"**: Every mutation or filter change regenerates the entire `<div id="app">` container via `renderAppSSE`. Because Brotli compresses structured HTML by ~25×–40× (a ~125 KB HTML payload shrinks to ~4.7 KB on the wire) and `quicktemplate` renders it in microseconds, every KPI card, uncategorized badge, category tree, split editor, and Google Chart stays **100% synchronized** with zero manual client-side cache invalidation.
- **Tier 2 — Targeted Virtualizer Range Morph**: Scrolling through 1,000+ transactions hits `/transactions/range` (or `/dashboard/items/range`), which patches *only* `#tbl-transactions` (or `#tbl-dashboard-items`) and its two range signals—keeping the table's scroll container, `<ui5-table-virtualizer>`, and sticky header untouched while recycling the ~24–32 visible row slots in place.

---

## 5.2 Brotli HTTP Compression Middleware

To guarantee that **every** response—initial full-page `GET /` loads, embedded static assets (`/static/app.js`, `/static/styles.css`), and **Datastar SSE `text/event-stream` responses**—is cleanly Brotli-compressed (`Content-Encoding: br`) and properly finalized with a Brotli end-of-stream block, we wrap the entire HTTP mux in a streaming Brotli middleware backed by `github.com/andybalholm/brotli` (configured at level `4`, which hits the sweet spot between high compression ratio and sub-millisecond latency).

Why handle SSE Brotli compression in middleware rather than solely inside `datastar.WithCompression`? Because `datastar.ServerSentEventGenerator` is designed for open-ended streams and has no `Close()` method; a short-lived request/response SSE patch would omit the final Brotli EOS frame unless the wrapping `brotli.Writer` is explicitly closed when the handler returns. By implementing `Flush()` on `brotliResponseWriter` (flushing the Brotli encoder first and then the underlying `http.Flusher`) and closing the encoder via `defer bw.Close()`, we get both real-time per-event SSE flushing *and* valid Brotli stream termination for every browser and HTTP client.

```go internal/web/brotli.go
package web

import (
	"bufio"
	"net"
	"net/http"
	"strings"

	"github.com/andybalholm/brotli"
)

type brotliResponseWriter struct {
	http.ResponseWriter
	writer      *brotli.Writer
	wroteHeader bool
}

func (b *brotliResponseWriter) WriteHeader(statusCode int) {
	if b.wroteHeader {
		return
	}
	b.wroteHeader = true
	b.Header().Del("Content-Length")
	b.ResponseWriter.WriteHeader(statusCode)
}

func (b *brotliResponseWriter) Write(p []byte) (int, error) {
	if !b.wroteHeader {
		if b.Header().Get("Content-Type") == "" {
			b.Header().Set("Content-Type", http.DetectContentType(p))
		}
		b.WriteHeader(http.StatusOK)
	}
	return b.writer.Write(p)
}

func (b *brotliResponseWriter) Flush() {
	if !b.wroteHeader {
		b.WriteHeader(http.StatusOK)
	}
	_ = b.writer.Flush()
	if f, ok := b.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

func (b *brotliResponseWriter) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	if h, ok := b.ResponseWriter.(http.Hijacker); ok {
		return h.Hijack()
	}
	return nil, nil, http.ErrNotSupported
}

// BrotliMiddleware compresses HTTP and Datastar SSE responses using Brotli whenever the client
// advertises "br" in Accept-Encoding, flushing per SSE event and emitting the final Brotli
// end-of-stream block when the handler returns.
func BrotliMiddleware(level int) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Add("Vary", "Accept-Encoding")
			if !strings.Contains(r.Header.Get("Accept-Encoding"), "br") {
				next.ServeHTTP(w, r)
				return
			}

			w.Header().Set("Content-Encoding", "br")
			bw := brotli.NewWriterLevel(w, level)
			defer bw.Close()

			next.ServeHTTP(&brotliResponseWriter{
				ResponseWriter: w,
				writer:         bw,
			}, r)
		})
	}
}
```

---

## 5.3 Datastar Signals & View State

Browser controls such as `<select>` and `<input>` often produce string representations of numbers (`"42"` or `""`) when bound via `data-bind`. If Go's `encoding/json` tried to decode `"42"` into a strict `int64`, signal deserialization would fail silently or reject the request. We solve this once with `FlexInt64`, which cleanly unmarshals JSON numbers (`42`), numeric strings (`"42"`), and empty/null values (`""`, `null` → `0`).

Notice how the `Signals` struct acts as a complete, strongly typed contract between browser and server:

- **Navigation & Global Filters**: `Tab`, `DateFrom`, `DateTo`, `AccountID`, `CategoryID`, `Search`, `UncategorizedOnly`, `IncludeTransfers`, `TxSortBy`, `TxSortDir`.
- **Virtualized Table Windows**: `TxRangeFirst`/`TxRangeLast` (default `[0, 32)`) and `DashRangeFirst`/`DashRangeLast` (default `[0, 24)`). Storing the active window in signals ensures that if the user scrolls to row 900 and clicks *Transfer* or assigns a category, the subsequent full-page morph re-renders the exact slice around row 900 instead of jumping back to row 0! `clampRange` bounds every window to at most `txMaxWindow` (`100`) rows and clamps cleanly if a filter or mutation shrinks the result set.
- **Transient Form & Editor State**: Category creation/editing (`NewCat*`, `EditCat*`), rule creation (`Rule*`), and the inline multi-category split editor (`SplitTxID`, `SplitRows`). Keeping these in Datastar signals means even adding/removing split lines or opening an inline category edit panel is handled by straightforward Go handlers with zero client-side state machines.

```go internal/web/state.go
package web

import (
	"bytes"
	"encoding/json"
	"strconv"
	"strings"

	"fin/internal/importer"
	"fin/internal/report"
	"fin/internal/store"
)

// FlexInt64 unmarshals JSON numbers as well as numeric or empty JSON strings into int64.
type FlexInt64 int64

func (f *FlexInt64) UnmarshalJSON(data []byte) error {
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		*f = 0
		return nil
	}
	if trimmed[0] == '"' {
		var s string
		if err := json.Unmarshal(trimmed, &s); err != nil {
			return err
		}
		s = strings.TrimSpace(s)
		if s == "" {
			*f = 0
			return nil
		}
		v, err := strconv.ParseInt(s, 10, 64)
		if err != nil {
			*f = 0
			return nil
		}
		*f = FlexInt64(v)
		return nil
	}
	var v int64
	if err := json.Unmarshal(trimmed, &v); err != nil {
		var fl float64
		if err2 := json.Unmarshal(trimmed, &fl); err2 != nil {
			return err
		}
		*f = FlexInt64(int64(fl))
		return nil
	}
	*f = FlexInt64(v)
	return nil
}

// SplitRowSignal represents a single row inside the interactive multi-category split editor.
type SplitRowSignal struct {
	CategoryID FlexInt64 `json:"categoryId"`
	Amount     string    `json:"amount"`
	Memo       string    `json:"memo"`
}

// Signals holds the full client-side Datastar signal state sent on every request.
type Signals struct {
	Tab               string    `json:"tab"`
	DateFrom          string    `json:"dateFrom"`
	DateTo            string    `json:"dateTo"`
	AccountID         FlexInt64 `json:"accountId"`
	CategoryID        FlexInt64 `json:"categoryId"`
	Search            string    `json:"search"`
	UncategorizedOnly bool      `json:"uncategorizedOnly"`
	IncludeTransfers  bool      `json:"includeTransfers"`
	TxSortBy          string    `json:"txSortBy"`
	TxSortDir         string    `json:"txSortDir"`
	TxRangeFirst      FlexInt64 `json:"txRangeFirst"`
	TxRangeLast       FlexInt64 `json:"txRangeLast"`
	DashRangeFirst    FlexInt64 `json:"dashRangeFirst"`
	DashRangeLast     FlexInt64 `json:"dashRangeLast"`

	// Category creation & editing signals
	NewCatName      string    `json:"newCatName"`
	NewCatParentID  FlexInt64 `json:"newCatParentId"`
	NewCatColor     string    `json:"newCatColor"`
	EditCatID       FlexInt64 `json:"editCatId"`
	EditCatName     string    `json:"editCatName"`
	EditCatParentID FlexInt64 `json:"editCatParentId"`
	EditCatColor    string    `json:"editCatColor"`

	// Categorization rule form signals
	RulePattern      string    `json:"rulePattern"`
	RuleIsRegex      bool      `json:"ruleIsRegex"`
	RuleInstitution  string    `json:"ruleInstitution"`
	RuleCategoryID   FlexInt64 `json:"ruleCategoryId"`
	RuleMarkTransfer bool      `json:"ruleMarkTransfer"`
	RulePriority     FlexInt64 `json:"rulePriority"`

	// Inline multi-category split editor signals
	SplitTxID FlexInt64        `json:"splitTxId"`
	SplitRows []SplitRowSignal `json:"splitRows"`
}

const (
	txDefaultWindow   = 32
	txBufferRows      = 4
	txMaxWindow       = 100
	dashDefaultWindow = 24
)

// DefaultSignals initializes sensible defaults for a fresh page load.
func DefaultSignals() Signals {
	return Signals{
		Tab:              "dashboard",
		IncludeTransfers: true,
		TxSortBy:         "date",
		TxSortDir:        "desc",
		TxRangeFirst:     0,
		TxRangeLast:      txDefaultWindow,
		DashRangeFirst:   0,
		DashRangeLast:    dashDefaultWindow,
		NewCatColor:      "#0a6ed1",
		RulePriority:     100,
	}
}

func clampRange(first, last, total, defaultWindow int) (int, int) {
	if first < 0 {
		first = 0
	}
	if last <= first {
		last = first + defaultWindow
	}
	if last-first > txMaxWindow {
		last = first + txMaxWindow
	}
	if total > 0 && first >= total {
		w := last - first
		first = total - w
		if first < 0 {
			first = 0
		}
		last = total
	}
	if first == 0 && last < defaultWindow {
		last = defaultWindow
	}
	return first, last
}

func (s *Signals) normalize() {
	switch s.Tab {
	case "dashboard", "transactions", "categories", "rules", "import":
	default:
		s.Tab = "dashboard"
	}
	switch s.TxSortBy {
	case "date", "amount":
	default:
		s.TxSortBy = "date"
	}
	switch s.TxSortDir {
	case "asc", "desc":
	default:
		s.TxSortDir = "desc"
	}
	txFirst, txLast := clampRange(int(s.TxRangeFirst), int(s.TxRangeLast), 0, txDefaultWindow)
	s.TxRangeFirst = FlexInt64(txFirst)
	s.TxRangeLast = FlexInt64(txLast)
	dashFirst, dashLast := clampRange(int(s.DashRangeFirst), int(s.DashRangeLast), 0, dashDefaultWindow)
	s.DashRangeFirst = FlexInt64(dashFirst)
	s.DashRangeLast = FlexInt64(dashLast)
	if strings.TrimSpace(s.NewCatColor) == "" {
		s.NewCatColor = "#0a6ed1"
	}
	if s.RulePriority <= 0 {
		s.RulePriority = 100
	}
}

// FlashMessage displays feedback banners (Positive, Negative, Information) in UI5 MessageStrip.
type FlashMessage struct {
	Design string // "Positive", "Negative", "Information", "Critical"
	Text   string
}

// PageData is the complete server-side view model rendered into templates/app.html.
type PageData struct {
	RenderSeq         int64
	Signals           Signals
	SignalsJSON       string
	Flash             *FlashMessage
	LastImport        *importer.ImportSummary
	Accounts          []store.Account
	Categories        []store.Category
	Rules             []store.Rule
	Transactions      []store.Transaction
	TxTotalCount      int
	TxRangeFirst      int
	DashItems         []report.ItemLine
	DashItemsTotal    int
	DashRangeFirst    int
	Report            report.Summary
	SplitTransaction  *store.Transaction
	SplitRemainingGBP string
	SplitRemainingErr bool
}
```

---

## 5.4 HTTP Router & Full-Page / Range Morphing Handlers

All HTTP routes use Go 1.22+'s standard `http.ServeMux` method and path-parameter routing (`POST /transactions/{id}/category`, `POST /categories/{id}/delete`, etc.)—no third-party router dependency needed.

Every state-changing handler concludes by calling `s.renderAppSSE(w, r, sig, flash, lastImport)`, which:
1. Rebuilds the `PageData` view model from SQLite (using tab-aware queries so inactive tabs skip heavy work).
2. Renders the compiled `quicktemplate` `App(data)` function using pooled byte buffers with zero reflection.
3. Opens a Datastar SSE stream via `datastar.NewSSE(w, r)` (automatically Brotli-compressed and finalized by `BrotliMiddleware`).
4. Calls `sse.PatchElements(App(data))` to morph `#app` in place and `sse.PatchSignals([]byte(data.SignalsJSON))` to keep client signals synchronized.

Meanwhile, the two scroll endpoints (`GET /transactions/range` and `GET /dashboard/items/range`) serve `<ui5-table-virtualizer>` by adding a `±txBufferRows` (`±4`-row) buffer around the requested `[first, last]` viewport range, querying only that slice, and patching `#tbl-transactions` or `#tbl-dashboard-items` in place. That small buffer absorbs gentle wheel scrolling inside the browser at 60 fps with **zero** network requests until the user actually scrolls past the buffered margin.

```go internal/web/server.go
package web

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"

	"github.com/starfederation/datastar-go/datastar"

	"fin/internal/importer"
	"fin/internal/report"
	"fin/internal/rules"
	"fin/internal/static"
	"fin/internal/store"
)

// Server serves the Fin web application.
type Server struct {
	store     store.Store
	mux       *http.ServeMux
	sampleDir string
	renderSeq atomic.Int64
}

// NewServer constructs the HTTP server and mounts all routes.
func NewServer(st store.Store, sampleDir string) (*Server, error) {
	s := &Server{
		store:     st,
		mux:       http.NewServeMux(),
		sampleDir: sampleDir,
	}
	s.registerRoutes()
	return s, nil
}

// Handler returns the root http.Handler wrapped in Brotli compression middleware.
func (s *Server) Handler() http.Handler {
	return BrotliMiddleware(4)(s.mux)
}

func (s *Server) registerRoutes() {
	// Embedded frontend bundle (Datastar v1 + UI5 Web Components + Google Chart + CSS)
	s.mux.Handle("GET /static/", http.StripPrefix("/static/", http.FileServer(static.HTTPFileSystem())))

	// Full initial HTML page load
	s.mux.HandleFunc("GET /", s.handleIndex)

	// Datastar full-page regeneration endpoint (filters, tabs, drill-down)
	s.mux.HandleFunc("GET /app", s.handleRefresh)
	// Virtualized viewport range endpoints triggered by ui5-table-virtualizer range-change
	s.mux.HandleFunc("GET /transactions/range", s.handleTransactionsRange)
	s.mux.HandleFunc("GET /dashboard/items/range", s.handleDashboardItemsRange)

	// CSV import endpoints
	s.mux.HandleFunc("POST /import", s.handleImportCSV)
	s.mux.HandleFunc("POST /import/sample", s.handleImportSample)

	// Transaction categorization, transfer toggle, and split editor endpoints
	s.mux.HandleFunc("POST /transactions/{id}/category", s.handleSetTransactionCategory)
	s.mux.HandleFunc("POST /transactions/{id}/transfer", s.handleToggleTransfer)
	s.mux.HandleFunc("POST /transactions/{id}/split/open", s.handleOpenSplit)
	s.mux.HandleFunc("POST /transactions/split/add-row", s.handleSplitAddRow)
	s.mux.HandleFunc("POST /transactions/split/remove-row/{idx}", s.handleSplitRemoveRow)
	s.mux.HandleFunc("POST /transactions/split/save", s.handleSplitSave)
	s.mux.HandleFunc("POST /transactions/split/close", s.handleSplitClose)

	// Hierarchical category CRUD
	s.mux.HandleFunc("POST /categories", s.handleCreateCategory)
	s.mux.HandleFunc("POST /categories/{id}/edit", s.handleStartEditCategory)
	s.mux.HandleFunc("POST /categories/edit/cancel", s.handleCancelEditCategory)
	s.mux.HandleFunc("POST /categories/{id}/save", s.handleSaveCategory)
	s.mux.HandleFunc("POST /categories/{id}/delete", s.handleDeleteCategory)

	// Auto-categorization rules
	s.mux.HandleFunc("POST /rules", s.handleCreateRule)
	s.mux.HandleFunc("POST /rules/{id}/delete", s.handleDeleteRule)
	s.mux.HandleFunc("POST /rules/apply", s.handleApplyRules)
}

<<<web view builder and sse renderer>>>
<<<web import handlers>>>
<<<web transaction and split handlers>>>
<<<web category and rule handlers>>>
```

### Building the View Model & Streaming Brotli SSE

Look closely at `buildPageData`: on the **Dashboard** and **Categories** tabs, it loads all transactions within the date/account window to compute the full hierarchical report and Google Charts JSON. On the **Transactions**, **Rules**, and **Import** tabs, however, it skips loading the entire ledger and instead computes only `CategoryOptions`, the uncategorized badge count (`CountTransactions`), and (for Transactions) the exact `LIMIT`/`OFFSET` window currently visible in `<ui5-table-virtualizer>`. This tab-aware short-circuit keeps filter toggles, sorting, and inline edits sub-100ms even when the database holds thousands of transactions.

```go "web view builder and sse renderer"
func (s *Server) readSignals(r *http.Request) Signals {
	sig := DefaultSignals()
	_ = datastar.ReadSignals(r, &sig)
	sig.normalize()
	return sig
}

func (s *Server) buildPageData(ctx context.Context, sig Signals, flash *FlashMessage, lastImport *importer.ImportSummary) (PageData, error) {
	sig.normalize()

	accounts, err := s.store.ListAccounts(ctx)
	if err != nil {
		return PageData{}, err
	}
	categories, err := s.store.ListCategories(ctx)
	if err != nil {
		return PageData{}, err
	}
	ruleList, err := s.store.ListRules(ctx)
	if err != nil {
		return PageData{}, err
	}

	var rep report.Summary
	if sig.Tab == "dashboard" || sig.Tab == "categories" {
		// Report uses all transactions within the date/account window (including transfers, so
		// the summary can report how many transfers were excluded).
		reportTxs, err := s.store.ListTransactions(ctx, store.TransactionFilter{
			DateFrom:         sig.DateFrom,
			DateTo:           sig.DateTo,
			AccountID:        int64(sig.AccountID),
			IncludeTransfers: true,
		})
		if err != nil {
			return PageData{}, err
		}
		rep = report.Build(categories, reportTxs, int64(sig.CategoryID))
	} else {
		// On Transactions, Rules, and Import tabs we avoid loading all transactions and
		// computing full charts/rollups; we only need category options and the uncategorized badge count.
		_, _, _, opts := report.BuildTree(categories)
		rep.CategoryOptions = opts
		uncatCount, err := s.store.CountTransactions(ctx, store.TransactionFilter{
			DateFrom:          sig.DateFrom,
			DateTo:            sig.DateTo,
			AccountID:         int64(sig.AccountID),
			UncategorizedOnly: true,
			IncludeTransfers:  false,
		})
		if err != nil {
			return PageData{}, err
		}
		rep.UncategorizedCount = uncatCount
	}

	// Transactions ledger applies search, uncategorized, category subtree, and transfer filters.
	txFilter := store.TransactionFilter{
		DateFrom:          sig.DateFrom,
		DateTo:            sig.DateTo,
		AccountID:         int64(sig.AccountID),
		Search:            sig.Search,
		UncategorizedOnly: sig.UncategorizedOnly,
		IncludeTransfers:  sig.IncludeTransfers,
		SortBy:            sig.TxSortBy,
		SortDir:           sig.TxSortDir,
	}
	if int64(sig.CategoryID) > 0 && !sig.UncategorizedOnly {
		txFilter.CategoryIDs = report.SubtreeIDsForCategory(categories, int64(sig.CategoryID))
	}

	txTotalCount, err := s.store.CountTransactions(ctx, txFilter)
	if err != nil {
		return PageData{}, err
	}

	var txs []store.Transaction
	txFirst, txLast := clampRange(int(sig.TxRangeFirst), int(sig.TxRangeLast), txTotalCount, txDefaultWindow)
	sig.TxRangeFirst = FlexInt64(txFirst)
	sig.TxRangeLast = FlexInt64(txLast)
	if sig.Tab == "transactions" && txTotalCount > 0 {
		txFilter.Offset = txFirst
		txFilter.Limit = txLast - txFirst
		txs, err = s.store.ListTransactions(ctx, txFilter)
		if err != nil {
			return PageData{}, err
		}
	}

	var dashItems []report.ItemLine
	dashItemsTotal := len(rep.SelectedItems)
	dashFirst, dashLast := clampRange(int(sig.DashRangeFirst), int(sig.DashRangeLast), dashItemsTotal, dashDefaultWindow)
	sig.DashRangeFirst = FlexInt64(dashFirst)
	sig.DashRangeLast = FlexInt64(dashLast)
	if sig.Tab == "dashboard" && dashItemsTotal > 0 {
		end := dashLast
		if end > dashItemsTotal {
			end = dashItemsTotal
		}
		if dashFirst < end {
			dashItems = rep.SelectedItems[dashFirst:end]
		}
	}

	var splitTx *store.Transaction
	var splitRemGBP string
	var splitRemErr bool
	if int64(sig.SplitTxID) > 0 {
		if tx, err := s.store.GetTransaction(ctx, int64(sig.SplitTxID)); err == nil {
			splitTx = &tx
			var allocated int64
			for _, row := range sig.SplitRows {
				if p, err := store.ParsePence(row.Amount); err == nil {
					allocated += p
				}
			}
			rem := tx.AmountPence - allocated
			splitRemGBP = store.FormatGBP(rem)
			splitRemErr = rem != 0
		}
	}

	sigBytes, _ := json.Marshal(sig)
	return PageData{
		RenderSeq:           s.renderSeq.Add(1),
		Signals:             sig,
		SignalsJSON:         string(sigBytes),
		Flash:               flash,
		LastImport:          lastImport,
		Accounts:            accounts,
		Categories:          categories,
		Rules:               ruleList,
		Transactions:      txs,
		TxTotalCount:      txTotalCount,
		TxRangeFirst:      txFirst,
		DashItems:         dashItems,
		DashItemsTotal:    dashItemsTotal,
		DashRangeFirst:    dashFirst,
		Report:            rep,
		SplitTransaction:    splitTx,
		SplitRemainingGBP:   splitRemGBP,
		SplitRemainingErr:   splitRemErr,
	}, nil
}

func (s *Server) handleTransactionsRange(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	sig := s.readSignals(r)
	first, _ := strconv.Atoi(r.URL.Query().Get("first"))
	last, _ := strconv.Atoi(r.URL.Query().Get("last"))
	if first < 0 {
		first = 0
	}
	if last <= first {
		last = first + txDefaultWindow
	}

	categories, err := s.store.ListCategories(ctx)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	_, _, _, opts := report.BuildTree(categories)

	txFilter := store.TransactionFilter{
		DateFrom:          sig.DateFrom,
		DateTo:            sig.DateTo,
		AccountID:         int64(sig.AccountID),
		Search:            sig.Search,
		UncategorizedOnly: sig.UncategorizedOnly,
		IncludeTransfers:  sig.IncludeTransfers,
		SortBy:            sig.TxSortBy,
		SortDir:           sig.TxSortDir,
	}
	if int64(sig.CategoryID) > 0 && !sig.UncategorizedOnly {
		txFilter.CategoryIDs = report.SubtreeIDsForCategory(categories, int64(sig.CategoryID))
	}

	txTotalCount, err := s.store.CountTransactions(ctx, txFilter)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}

	bufFirst := first - txBufferRows
	if bufFirst < 0 {
		bufFirst = 0
	}
	bufLast := last + txBufferRows
	if txTotalCount > 0 && bufLast > txTotalCount {
		bufLast = txTotalCount
	}
	bufFirst, bufLast = clampRange(bufFirst, bufLast, txTotalCount, txDefaultWindow)

	var txs []store.Transaction
	if txTotalCount > 0 {
		txFilter.Offset = bufFirst
		txFilter.Limit = bufLast - bufFirst
		txs, err = s.store.ListTransactions(ctx, txFilter)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
	}

	sig.TxRangeFirst = FlexInt64(bufFirst)
	sig.TxRangeLast = FlexInt64(bufLast)

	data := PageData{
		Signals:      sig,
		Transactions: txs,
		TxTotalCount: txTotalCount,
		TxRangeFirst: bufFirst,
		Report:       report.Summary{CategoryOptions: opts},
	}

	sse := datastar.NewSSE(w, r)
	_ = sse.PatchElements(TxTable(data))
	_ = sse.PatchSignals([]byte(fmt.Sprintf(`{"txRangeFirst":%d,"txRangeLast":%d}`, bufFirst, bufLast)))
}

func (s *Server) handleDashboardItemsRange(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	sig := s.readSignals(r)
	first, _ := strconv.Atoi(r.URL.Query().Get("first"))
	last, _ := strconv.Atoi(r.URL.Query().Get("last"))
	if first < 0 {
		first = 0
	}
	if last <= first {
		last = first + dashDefaultWindow
	}

	categories, err := s.store.ListCategories(ctx)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	reportTxs, err := s.store.ListTransactions(ctx, store.TransactionFilter{
		DateFrom:         sig.DateFrom,
		DateTo:           sig.DateTo,
		AccountID:        int64(sig.AccountID),
		IncludeTransfers: true,
	})
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	rep := report.Build(categories, reportTxs, int64(sig.CategoryID))
	total := len(rep.SelectedItems)

	bufFirst := first - txBufferRows
	if bufFirst < 0 {
		bufFirst = 0
	}
	bufLast := last + txBufferRows
	if total > 0 && bufLast > total {
		bufLast = total
	}
	bufFirst, bufLast = clampRange(bufFirst, bufLast, total, dashDefaultWindow)

	var chunk []report.ItemLine
	if total > 0 {
		end := bufLast
		if end > total {
			end = total
		}
		if bufFirst < end {
			chunk = rep.SelectedItems[bufFirst:end]
		}
	}

	data := PageData{
		DashItems:      chunk,
		DashItemsTotal: total,
		DashRangeFirst: bufFirst,
	}

	sse := datastar.NewSSE(w, r)
	_ = sse.PatchElements(DashItemsTable(data))
	_ = sse.PatchSignals([]byte(fmt.Sprintf(`{"dashRangeFirst":%d,"dashRangeLast":%d}`, bufFirst, bufLast)))
}

func (s *Server) handleIndex(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != "/" {
		http.NotFound(w, r)
		return
	}
	sig := DefaultSignals()
	data, err := s.buildPageData(r.Context(), sig, nil, nil)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	WriteLayout(w, data)
}

func (s *Server) handleRefresh(w http.ResponseWriter, r *http.Request) {
	sig := s.readSignals(r)
	s.renderAppSSE(w, r, sig, nil, nil)
}

// renderAppSSE regenerates the entire #app container and streams it to the browser over a
// Brotli-compressed Datastar SSE response ("fat morph").
func (s *Server) renderAppSSE(w http.ResponseWriter, r *http.Request, sig Signals, flash *FlashMessage, lastImport *importer.ImportSummary) {
	data, err := s.buildPageData(r.Context(), sig, flash, lastImport)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}

	sse := datastar.NewSSE(w, r)
	_ = sse.PatchElements(App(data))
	_ = sse.PatchSignals([]byte(data.SignalsJSON))
}
```

### CSV Upload & Sample Data Handlers

File uploads arrive via `multipart/form-data` using Datastar's `@post('/import', {contentType: 'form'})`. When the user clicks **Load Sample UK Statements**, we also seed a handful of starter auto-categorization rules (only if the user has no rules yet) so they immediately see automated Lloyds/Amex transfer detection and rule matching in action, while leaving several merchants uncategorized for hands-on categorization and splitting.

```go "web import handlers"
func (s *Server) handleImportCSV(w http.ResponseWriter, r *http.Request) {
	sig := DefaultSignals()
	sig.Tab = "import"

	if err := r.ParseMultipartForm(32 << 20); err != nil {
		s.renderAppSSE(w, r, sig, &FlashMessage{
			Design: "Negative",
			Text:   "Could not parse uploaded file: " + err.Error(),
		}, nil)
		return
	}

	file, header, err := r.FormFile("csvfile")
	if err != nil {
		s.renderAppSSE(w, r, sig, &FlashMessage{
			Design: "Negative",
			Text:   "Please select a Lloyds Bank, Barclays Bank, or American Express CSV file to import.",
		}, nil)
		return
	}
	defer file.Close()

	summary, err := importer.ImportCSV(r.Context(), s.store, header.Filename, file)
	if err != nil {
		s.renderAppSSE(w, r, sig, &FlashMessage{
			Design: "Negative",
			Text:   "Import failed: " + err.Error(),
		}, nil)
		return
	}

	flash := &FlashMessage{
		Design: "Positive",
		Text: fmt.Sprintf("Imported %d new transactions from %s (%s). Skipped %d duplicates; auto-categorized %d; flagged %d transfers.",
			summary.Imported, summary.Filename, strings.ToUpper(string(summary.Format)),
			summary.SkippedDupes, summary.AutoCategorized, summary.AutoTransfers),
	}
	s.renderAppSSE(w, r, sig, flash, &summary)
}

func (s *Server) handleImportSample(w http.ResponseWriter, r *http.Request) {
	sig := s.readSignals(r)
	sig.Tab = "dashboard"

	if err := s.seedSampleRulesIfEmpty(r.Context()); err != nil {
		s.renderAppSSE(w, r, sig, &FlashMessage{Design: "Negative", Text: err.Error()}, nil)
		return
	}

	files := []string{"lloyds_sample.csv", "barclays_sample.csv", "amex_sample.csv"}
	var totalImported, totalDupes, totalAuto, totalTransfers int
	for _, name := range files {
		fullPath := filepath.Join(s.sampleDir, name)
		f, err := os.Open(fullPath)
		if err != nil {
			s.renderAppSSE(w, r, sig, &FlashMessage{
				Design: "Negative",
				Text:   fmt.Sprintf("Could not open sample file %s: %v", name, err),
			}, nil)
			return
		}
		data, err := io.ReadAll(f)
		f.Close()
		if err != nil {
			s.renderAppSSE(w, r, sig, &FlashMessage{Design: "Negative", Text: err.Error()}, nil)
			return
		}
		sum, err := importer.ImportCSV(r.Context(), s.store, name, bytes.NewReader(data))
		if err != nil {
			s.renderAppSSE(w, r, sig, &FlashMessage{Design: "Negative", Text: err.Error()}, nil)
			return
		}
		totalImported += sum.Imported
		totalDupes += sum.SkippedDupes
		totalAuto += sum.AutoCategorized
		totalTransfers += sum.AutoTransfers
	}

	s.renderAppSSE(w, r, sig, &FlashMessage{
		Design: "Positive",
		Text: fmt.Sprintf("Loaded sample Lloyds + Barclays + Amex UK statements: %d imported, %d duplicates skipped, %d auto-categorized, %d inter-account transfers flagged.",
			totalImported, totalDupes, totalAuto, totalTransfers),
	}, nil)
}

func (s *Server) seedSampleRulesIfEmpty(ctx context.Context) error {
	existing, err := s.store.ListRules(ctx)
	if err != nil || len(existing) > 0 {
		return err
	}
	cats, err := s.store.ListCategories(ctx)
	if err != nil {
		return err
	}
	catByName := make(map[string]int64, len(cats))
	for _, c := range cats {
		catByName[strings.ToLower(c.Name)] = c.ID
	}

	addRule := func(pattern string, isRegex bool, inst, catName string, transfer bool, prio int) {
		var catPtr *int64
		if catName != "" {
			if id, ok := catByName[strings.ToLower(catName)]; ok {
				v := id
				catPtr = &v
			}
		}
		if !transfer && catPtr == nil {
			return
		}
		_, _ = s.store.CreateRule(ctx, store.Rule{
			Pattern:      pattern,
			IsRegex:      isRegex,
			Institution:  inst,
			CategoryID:   catPtr,
			MarkTransfer: transfer,
			Priority:     prio,
		})
	}

	// Flag Amex bill payment from Lloyds and matching credit on Amex as Transfers.
	addRule("AMERICAN EXPRESS", false, "lloyds", "", true, 10)
	addRule("PAYMENT RECEIVED", false, "amex", "", true, 10)
	// Common UK merchant patterns (intentionally leaving some merchants uncategorized for demo).
	addRule("TESCO|SAINSBURY|WAITROSE", true, "", "Groceries", false, 20)
	addRule("OCTOPUS ENERGY|THAMES WATER", true, "", "Utilities", false, 30)
	addRule("COUNCIL TAX", false, "", "Council Tax", false, 30)
	addRule("SHELL|BP CONNECT", true, "", "Fuel", false, 40)
	addRule("PRET A MANGER", false, "", "Coffee & Snacks", false, 50)
	addRule("NETFLIX", false, "", "Streaming & Subscriptions", false, 60)
	addRule("SALARY", false, "lloyds", "Salary", false, 70)
	return nil
}
```

### Transaction Categorization, Transfer Toggle & Split Editor Handlers

Notice how cleanly Datastar handles interactive multi-row editing without custom frontend JavaScript:

- Clicking **Split** posts to `/transactions/{id}/split/open`. Go populates `sig.SplitTxID` and pre-fills `sig.SplitRows` (either loading existing allocations or pre-splitting the transaction amount 50/50 to the exact penny) and streams the morphed `#app`—causing the inline Split Editor card to appear right above the ledger.
- Clicking **Add Split Line** or deleting a row simply mutates `sig.SplitRows` on the server and re-renders.
- Clicking **Save Split Allocations** parses every amount with `store.ParsePence` (never `float64`), validates that the sum matches `tx.AmountPence` transactionally in SQLite, clears `sig.SplitTxID`/`sig.SplitRows`, and shows a `Positive` or `Negative` `<ui5-message-strip>` flash banner.

```go "web transaction and split handlers"
func (s *Server) handleSetTransactionCategory(w http.ResponseWriter, r *http.Request) {
	sig := s.readSignals(r)
	txID, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		s.renderAppSSE(w, r, sig, &FlashMessage{Design: "Negative", Text: "Invalid transaction ID"}, nil)
		return
	}
	catID, err := strconv.ParseInt(r.URL.Query().Get("categoryId"), 10, 64)
	if err != nil {
		catID = 0
	}

	if err := s.store.SetTransactionCategory(r.Context(), txID, catID); err != nil {
		s.renderAppSSE(w, r, sig, &FlashMessage{Design: "Negative", Text: err.Error()}, nil)
		return
	}
	s.renderAppSSE(w, r, sig, nil, nil)
}

func (s *Server) handleToggleTransfer(w http.ResponseWriter, r *http.Request) {
	sig := s.readSignals(r)
	txID, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		s.renderAppSSE(w, r, sig, &FlashMessage{Design: "Negative", Text: "Invalid transaction ID"}, nil)
		return
	}
	tx, err := s.store.GetTransaction(r.Context(), txID)
	if err != nil {
		s.renderAppSSE(w, r, sig, &FlashMessage{Design: "Negative", Text: err.Error()}, nil)
		return
	}
	if err := s.store.SetTransactionTransfer(r.Context(), txID, !tx.IsTransfer); err != nil {
		s.renderAppSSE(w, r, sig, &FlashMessage{Design: "Negative", Text: err.Error()}, nil)
		return
	}
	s.renderAppSSE(w, r, sig, nil, nil)
}

func (s *Server) handleOpenSplit(w http.ResponseWriter, r *http.Request) {
	sig := s.readSignals(r)
	txID, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		s.renderAppSSE(w, r, sig, &FlashMessage{Design: "Negative", Text: "Invalid transaction ID"}, nil)
		return
	}
	tx, err := s.store.GetTransaction(r.Context(), txID)
	if err != nil {
		s.renderAppSSE(w, r, sig, &FlashMessage{Design: "Negative", Text: err.Error()}, nil)
		return
	}

	sig.SplitTxID = FlexInt64(tx.ID)
	sig.SplitRows = nil
	if len(tx.Allocations) >= 2 {
		for _, a := range tx.Allocations {
			sig.SplitRows = append(sig.SplitRows, SplitRowSignal{
				CategoryID: FlexInt64(a.CategoryID),
				Amount:     store.FormatPoundsInput(a.AmountPence),
				Memo:       a.Memo,
			})
		}
	} else {
		var existingCat int64
		if len(tx.Allocations) == 1 {
			existingCat = tx.Allocations[0].CategoryID
		}
		half := tx.AmountPence / 2
		other := tx.AmountPence - half
		sig.SplitRows = []SplitRowSignal{
			{CategoryID: FlexInt64(existingCat), Amount: store.FormatPoundsInput(half), Memo: ""},
			{CategoryID: 0, Amount: store.FormatPoundsInput(other), Memo: ""},
		}
	}
	s.renderAppSSE(w, r, sig, nil, nil)
}

func (s *Server) handleSplitAddRow(w http.ResponseWriter, r *http.Request) {
	sig := s.readSignals(r)
	sig.SplitRows = append(sig.SplitRows, SplitRowSignal{Amount: "0.00"})
	s.renderAppSSE(w, r, sig, nil, nil)
}

func (s *Server) handleSplitRemoveRow(w http.ResponseWriter, r *http.Request) {
	sig := s.readSignals(r)
	idx, err := strconv.Atoi(r.PathValue("idx"))
	if err == nil && idx >= 0 && idx < len(sig.SplitRows) && len(sig.SplitRows) > 1 {
		sig.SplitRows = append(sig.SplitRows[:idx], sig.SplitRows[idx+1:]...)
	}
	s.renderAppSSE(w, r, sig, nil, nil)
}

func (s *Server) handleSplitSave(w http.ResponseWriter, r *http.Request) {
	sig := s.readSignals(r)
	if int64(sig.SplitTxID) <= 0 {
		s.renderAppSSE(w, r, sig, &FlashMessage{Design: "Negative", Text: "No transaction selected for split"}, nil)
		return
	}

	allocs := make([]store.Allocation, 0, len(sig.SplitRows))
	for i, row := range sig.SplitRows {
		pence, err := store.ParsePence(row.Amount)
		if err != nil {
			s.renderAppSSE(w, r, sig, &FlashMessage{
				Design: "Negative",
				Text:   fmt.Sprintf("Split row %d has invalid amount %q", i+1, row.Amount),
			}, nil)
			return
		}
		if int64(row.CategoryID) <= 0 {
			s.renderAppSSE(w, r, sig, &FlashMessage{
				Design: "Negative",
				Text:   fmt.Sprintf("Split row %d must select a category", i+1),
			}, nil)
			return
		}
		allocs = append(allocs, store.Allocation{
			CategoryID:  int64(row.CategoryID),
			AmountPence: pence,
			Memo:        row.Memo,
		})
	}

	if err := s.store.SetTransactionAllocations(r.Context(), int64(sig.SplitTxID), allocs); err != nil {
		s.renderAppSSE(w, r, sig, &FlashMessage{Design: "Negative", Text: err.Error()}, nil)
		return
	}

	sig.SplitTxID = 0
	sig.SplitRows = nil
	s.renderAppSSE(w, r, sig, &FlashMessage{
		Design: "Positive",
		Text:   "Saved split transaction allocations.",
	}, nil)
}

func (s *Server) handleSplitClose(w http.ResponseWriter, r *http.Request) {
	sig := s.readSignals(r)
	sig.SplitTxID = 0
	sig.SplitRows = nil
	s.renderAppSSE(w, r, sig, nil, nil)
}
```

### Category Tree & Rule Management Handlers

```go "web category and rule handlers"
func (s *Server) handleCreateCategory(w http.ResponseWriter, r *http.Request) {
	sig := s.readSignals(r)
	var parentPtr *int64
	if int64(sig.NewCatParentID) > 0 {
		v := int64(sig.NewCatParentID)
		parentPtr = &v
	}

	cat, err := s.store.CreateCategory(r.Context(), parentPtr, sig.NewCatName, sig.NewCatColor)
	if err != nil {
		s.renderAppSSE(w, r, sig, &FlashMessage{Design: "Negative", Text: err.Error()}, nil)
		return
	}

	sig.NewCatName = ""
	s.renderAppSSE(w, r, sig, &FlashMessage{
		Design: "Positive",
		Text:   fmt.Sprintf("Created category %q.", cat.Name),
	}, nil)
}

func (s *Server) handleStartEditCategory(w http.ResponseWriter, r *http.Request) {
	sig := s.readSignals(r)
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		s.renderAppSSE(w, r, sig, nil, nil)
		return
	}
	cats, _ := s.store.ListCategories(r.Context())
	for _, c := range cats {
		if c.ID == id {
			sig.EditCatID = FlexInt64(c.ID)
			sig.EditCatName = c.Name
			if c.ParentID != nil {
				sig.EditCatParentID = FlexInt64(*c.ParentID)
			} else {
				sig.EditCatParentID = 0
			}
			sig.EditCatColor = c.Color
			break
		}
	}
	s.renderAppSSE(w, r, sig, nil, nil)
}

func (s *Server) handleCancelEditCategory(w http.ResponseWriter, r *http.Request) {
	sig := s.readSignals(r)
	sig.EditCatID = 0
	sig.EditCatName = ""
	sig.EditCatParentID = 0
	s.renderAppSSE(w, r, sig, nil, nil)
}

func (s *Server) handleSaveCategory(w http.ResponseWriter, r *http.Request) {
	sig := s.readSignals(r)
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		s.renderAppSSE(w, r, sig, &FlashMessage{Design: "Negative", Text: "Invalid category ID"}, nil)
		return
	}
	var parentPtr *int64
	if int64(sig.EditCatParentID) > 0 {
		v := int64(sig.EditCatParentID)
		parentPtr = &v
	}
	if err := s.store.UpdateCategory(r.Context(), id, parentPtr, sig.EditCatName, sig.EditCatColor); err != nil {
		s.renderAppSSE(w, r, sig, &FlashMessage{Design: "Negative", Text: err.Error()}, nil)
		return
	}
	sig.EditCatID = 0
	sig.EditCatName = ""
	sig.EditCatParentID = 0
	s.renderAppSSE(w, r, sig, &FlashMessage{Design: "Positive", Text: "Category updated."}, nil)
}

func (s *Server) handleDeleteCategory(w http.ResponseWriter, r *http.Request) {
	sig := s.readSignals(r)
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		s.renderAppSSE(w, r, sig, &FlashMessage{Design: "Negative", Text: "Invalid category ID"}, nil)
		return
	}
	if err := s.store.DeleteCategory(r.Context(), id); err != nil {
		s.renderAppSSE(w, r, sig, &FlashMessage{Design: "Negative", Text: err.Error()}, nil)
		return
	}
	if int64(sig.CategoryID) == id {
		sig.CategoryID = 0
	}
	s.renderAppSSE(w, r, sig, &FlashMessage{Design: "Positive", Text: "Category deleted."}, nil)
}

func (s *Server) handleCreateRule(w http.ResponseWriter, r *http.Request) {
	sig := s.readSignals(r)
	if err := rules.ValidatePattern(sig.RulePattern, sig.RuleIsRegex); err != nil {
		s.renderAppSSE(w, r, sig, &FlashMessage{Design: "Negative", Text: err.Error()}, nil)
		return
	}

	var catPtr *int64
	if int64(sig.RuleCategoryID) > 0 {
		v := int64(sig.RuleCategoryID)
		catPtr = &v
	}
	_, err := s.store.CreateRule(r.Context(), store.Rule{
		Pattern:      sig.RulePattern,
		IsRegex:      sig.RuleIsRegex,
		Institution:  sig.RuleInstitution,
		CategoryID:   catPtr,
		MarkTransfer: sig.RuleMarkTransfer,
		Priority:     int(sig.RulePriority),
	})
	if err != nil {
		s.renderAppSSE(w, r, sig, &FlashMessage{Design: "Negative", Text: err.Error()}, nil)
		return
	}

	sig.RulePattern = ""
	sig.RuleIsRegex = false
	sig.RuleMarkTransfer = false
	s.renderAppSSE(w, r, sig, &FlashMessage{Design: "Positive", Text: "Rule created."}, nil)
}

func (s *Server) handleDeleteRule(w http.ResponseWriter, r *http.Request) {
	sig := s.readSignals(r)
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		s.renderAppSSE(w, r, sig, &FlashMessage{Design: "Negative", Text: "Invalid rule ID"}, nil)
		return
	}
	if err := s.store.DeleteRule(r.Context(), id); err != nil {
		s.renderAppSSE(w, r, sig, &FlashMessage{Design: "Negative", Text: err.Error()}, nil)
		return
	}
	s.renderAppSSE(w, r, sig, &FlashMessage{Design: "Positive", Text: "Rule deleted."}, nil)
}

func (s *Server) handleApplyRules(w http.ResponseWriter, r *http.Request) {
	sig := s.readSignals(r)
	stats, err := rules.ApplyToUncategorized(r.Context(), s.store)
	if err != nil {
		s.renderAppSSE(w, r, sig, &FlashMessage{Design: "Negative", Text: err.Error()}, nil)
		return
	}
	s.renderAppSSE(w, r, sig, &FlashMessage{
		Design: "Positive",
		Text: fmt.Sprintf("Evaluated %d uncategorized transactions: categorized %d and flagged %d transfers.",
			stats.Checked, stats.Categorized, stats.MarkedTransfers),
	}, nil)
}
```

---

[← Chapter 4: Categorization Rules & Reporting](04-Categorization-and-Reporting.md) | [Contents](../README.md) | [Next: Frontend UI & Asset Packaging →](06-Frontend-UI-and-Packaging.md)
