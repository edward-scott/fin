[← Chapter 4: Categorization Rules & Reporting](04-Categorization-and-Reporting.md) | [Contents](../README.md) | [Next: Frontend UI & Asset Packaging →](06-Frontend-UI-and-Packaging.md)

# Chapter 5: Web Server, Datastar & Brotli

This chapter implements the HTTP server that unites our SQLite store, CSV importer, rule engine, and hierarchical reporter with **Datastar v1** and **Brotli compression**.

Every user interaction follows one simple, unbreakable rule:

> **Mutate on the server → Recompute the entire view model → Regenerate the complete `<div id="app">` HTML → Stream it through Brotli-compressed Datastar SSE.**

Because Brotli compresses repetitive HTML markup by an order of magnitude and Datastar's morph engine updates only changed DOM nodes in place, we gain the simplicity of classic server-side page rendering with the responsiveness of a modern web application.

---

## 5.1 Brotli HTTP Compression Middleware

To guarantee that **every** response—initial full-page `GET /` loads, embedded static assets (`/static/app.js`, `/static/styles.css`), and **Datastar SSE `text/event-stream` responses**—is cleanly Brotli-compressed (`Content-Encoding: br`) and properly finalized with a Brotli end-of-stream block, we wrap the entire HTTP mux in a streaming Brotli middleware backed by `github.com/andybalholm/brotli`.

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

## 5.2 Datastar Signals & View State

Browser controls such as `<select>` and `<input>` often produce string representations of numbers (`"42"` or `""`). To prevent brittle JSON decoding errors when reading Datastar signals, we define `FlexInt64`, which cleanly unmarshals both JSON numbers (`42`) and JSON strings (`"42"`, `""`).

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
	TxLimit           FlexInt64 `json:"txLimit"`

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

const txChunkSize = 50

// DefaultSignals initializes sensible defaults for a fresh page load.
func DefaultSignals() Signals {
	return Signals{
		Tab:              "dashboard",
		IncludeTransfers: true,
		TxSortBy:         "date",
		TxSortDir:        "desc",
		TxLimit:          txChunkSize,
		NewCatColor:      "#0a6ed1",
		RulePriority:     100,
	}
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
	if s.TxLimit < txChunkSize {
		s.TxLimit = txChunkSize
	}
	if s.TxLimit > 5000 {
		s.TxLimit = 5000
	}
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
	Transactions        []store.Transaction
	TxTotalCount        int
	TxHasMore           bool
	TxNextOffset        int
	DashItems           []report.ItemLine
	DashItemsTotal      int
	DashItemsHasMore    bool
	DashItemsNextOffset int
	Report              report.Summary
	SplitTransaction  *store.Transaction
	SplitRemainingGBP string
	SplitRemainingErr bool
}
```

---

## 5.3 HTTP Router & Full-Page Morphing Handlers

All HTTP routes use Go 1.22+'s standard `http.ServeMux` method and path-parameter routing (`POST /transactions/{id}/category`, `POST /categories/{id}/delete`, etc.)—no third-party router dependency needed.

Every handler concludes by calling `s.renderAppSSE(w, r, sig, flash, lastImport)`, which:
1. Rebuilds the complete `PageData` view model from SQLite.
2. Executes the `app.html` Go template into an in-memory buffer.
3. Opens a Datastar SSE stream via `datastar.NewSSE(w, r)` (automatically Brotli-compressed and finalized by `BrotliMiddleware`).
4. Calls `sse.PatchElements(buf.String())` to morph the entire `#app` container in place and `sse.PatchSignals([]byte(data.SignalsJSON))` to keep client signals synchronized.

```go internal/web/server.go
package web

import (
	"bytes"
	"context"
	"embed"
	"encoding/json"
	"fmt"
	"html"
	"html/template"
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

//go:embed templates/*.html
var templateFS embed.FS

// Server serves the Fin web application.
type Server struct {
	store     store.Store
	templates *template.Template
	mux       *http.ServeMux
	sampleDir string
	renderSeq atomic.Int64
}

// NewServer constructs the HTTP server, parses embedded HTML templates, and mounts all routes.
func NewServer(st store.Store, sampleDir string) (*Server, error) {
	funcMap := template.FuncMap{
		"gbp":         store.FormatGBP,
		"poundsInput": store.FormatPoundsInput,
		"pct": func(v float64) string {
			return fmt.Sprintf("%.1f%%", v)
		},
		"indentPx": func(depth int) int {
			return depth * 22
		},
		"add": func(a, b int) int {
			return a + b
		},
		"sub": func(a, b int) int {
			return a - b
		},
		"derefInt64": func(p *int64) int64 {
			if p == nil {
				return 0
			}
			return *p
		},
		"eqInt64": func(a int64, b FlexInt64) bool {
			return a == int64(b)
		},
		"upper": strings.ToUpper,
		// jsonAttr safely HTML-escapes JSON attribute values (avoiding Go html/template's
		// URL percent-encoding on <google-chart data="..."> attributes).
		"jsonAttr": func(name, val string) template.HTMLAttr {
			return template.HTMLAttr(fmt.Sprintf(`%s="%s"`, name, html.EscapeString(val)))
		},
	}

	tmpl, err := template.New("").Funcs(funcMap).ParseFS(templateFS, "templates/*.html")
	if err != nil {
		return nil, fmt.Errorf("parse templates: %w", err)
	}

	s := &Server{
		store:     st,
		templates: tmpl,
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
	// Progressive infinite-scroll chunk endpoints triggered by data-on-intersect
	s.mux.HandleFunc("GET /transactions/more", s.handleTransactionsMore)
	s.mux.HandleFunc("GET /dashboard/items/more", s.handleDashboardItemsMore)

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

### Building the View Model & Streaming Full-Page Brotli SSE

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
	var txHasMore bool
	var txNextOffset int
	if sig.Tab == "transactions" && txTotalCount > 0 {
		txFilter.Limit = int(sig.TxLimit)
		txFilter.Offset = 0
		txs, err = s.store.ListTransactions(ctx, txFilter)
		if err != nil {
			return PageData{}, err
		}
		txNextOffset = len(txs)
		txHasMore = txNextOffset < txTotalCount
	}

	var dashItems []report.ItemLine
	dashItemsTotal := len(rep.SelectedItems)
	var dashItemsHasMore bool
	var dashItemsNextOffset int
	if sig.Tab == "dashboard" && dashItemsTotal > 0 {
		limit := txChunkSize
		if limit > dashItemsTotal {
			limit = dashItemsTotal
		}
		dashItems = rep.SelectedItems[:limit]
		dashItemsNextOffset = limit
		dashItemsHasMore = limit < dashItemsTotal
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
		Transactions:        txs,
		TxTotalCount:        txTotalCount,
		TxHasMore:           txHasMore,
		TxNextOffset:        txNextOffset,
		DashItems:           dashItems,
		DashItemsTotal:      dashItemsTotal,
		DashItemsHasMore:    dashItemsHasMore,
		DashItemsNextOffset: dashItemsNextOffset,
		Report:              rep,
		SplitTransaction:    splitTx,
		SplitRemainingGBP:   splitRemGBP,
		SplitRemainingErr:   splitRemErr,
	}, nil
}

func (s *Server) handleTransactionsMore(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	sig := s.readSignals(r)
	offset, _ := strconv.Atoi(r.URL.Query().Get("offset"))
	if offset < 0 {
		offset = 0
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

	txFilter.Limit = txChunkSize
	txFilter.Offset = offset
	txs, err := s.store.ListTransactions(ctx, txFilter)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}

	nextOffset := offset + len(txs)
	hasMore := nextOffset < txTotalCount && len(txs) > 0
	if int64(nextOffset) > int64(sig.TxLimit) {
		sig.TxLimit = FlexInt64(nextOffset)
	}

	data := PageData{
		Signals:      sig,
		Transactions: txs,
		TxTotalCount: txTotalCount,
		TxHasMore:    hasMore,
		TxNextOffset: nextOffset,
		Report:       report.Summary{CategoryOptions: opts},
	}

	var rowsBuf bytes.Buffer
	if len(txs) > 0 {
		if err := s.templates.ExecuteTemplate(&rowsBuf, "tx_rows.html", data); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
	}

	sse := datastar.NewSSE(w, r)
	if rowsBuf.Len() > 0 {
		_ = sse.PatchElements(rowsBuf.String(), datastar.WithSelector("#tbl-transactions"), datastar.WithModeAppend())
	}
	if hasMore {
		sentinel := fmt.Sprintf(
			`<div id="tx-load-more" class="fin-load-more" data-on-intersect__once="@get('/transactions/more?offset=%d')">Loading more transactions (%d of %d)...</div>`,
			nextOffset, nextOffset, txTotalCount,
		)
		_ = sse.PatchElements(sentinel, datastar.WithSelector("#tx-load-more"), datastar.WithModeReplace())
	} else {
		_ = sse.PatchElements("", datastar.WithSelector("#tx-load-more"), datastar.WithModeRemove())
	}
	_ = sse.PatchSignals([]byte(fmt.Sprintf(`{"txLimit":%d}`, sig.TxLimit)))
}

func (s *Server) handleDashboardItemsMore(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	sig := s.readSignals(r)
	offset, _ := strconv.Atoi(r.URL.Query().Get("offset"))
	if offset < 0 {
		offset = 0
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

	var chunk []report.ItemLine
	if offset < total {
		end := offset + txChunkSize
		if end > total {
			end = total
		}
		chunk = rep.SelectedItems[offset:end]
	}
	nextOffset := offset + len(chunk)
	hasMore := nextOffset < total && len(chunk) > 0

	data := PageData{
		DashItems:           chunk,
		DashItemsTotal:      total,
		DashItemsHasMore:    hasMore,
		DashItemsNextOffset: nextOffset,
	}

	var rowsBuf bytes.Buffer
	if len(chunk) > 0 {
		if err := s.templates.ExecuteTemplate(&rowsBuf, "dash_item_rows.html", data); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
	}

	sse := datastar.NewSSE(w, r)
	if rowsBuf.Len() > 0 {
		_ = sse.PatchElements(rowsBuf.String(), datastar.WithSelector("#tbl-dashboard-items"), datastar.WithModeAppend())
	}
	if hasMore {
		sentinel := fmt.Sprintf(
			`<div id="dash-items-load-more" class="fin-load-more" data-on-intersect__once="@get('/dashboard/items/more?offset=%d')">Loading more items (%d of %d)...</div>`,
			nextOffset, nextOffset, total,
		)
		_ = sse.PatchElements(sentinel, datastar.WithSelector("#dash-items-load-more"), datastar.WithModeReplace())
	} else {
		_ = sse.PatchElements("", datastar.WithSelector("#dash-items-load-more"), datastar.WithModeRemove())
	}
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
	if err := s.templates.ExecuteTemplate(w, "layout.html", data); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
	}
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

	var buf bytes.Buffer
	if err := s.templates.ExecuteTemplate(&buf, "app.html", data); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}

	sse := datastar.NewSSE(w, r)
	_ = sse.PatchElements(buf.String())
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
