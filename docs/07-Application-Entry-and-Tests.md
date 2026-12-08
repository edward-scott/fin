[← Chapter 6: Frontend UI & Asset Packaging](06-Frontend-UI-and-Packaging.md) | [Contents](../README.md)

# Chapter 7: Application Entry Point & Test Suite

In this final chapter we assemble the executable entry point (`cmd/fin/main.go`) and build a thorough automated test suite verifying every layer of Fin: SQLite persistence, deterministic sorting and tree cycle safety, Lloyds, Barclays, and Amex CSV parsing and deduplication, hierarchical reporting and Google Charts JSON serialization, Brotli compression, and Datastar SSE full-page and virtualized-range morphing.

---

## 7.1 CLI Entry Point (`cmd/fin/main.go`)

The entry point is intentionally minimal so Fin operates as a zero-config local binary (`./fin`) or container entrypoint:

1. **Configuration Flags**: `-addr` (default `127.0.0.1:8080` locally, `0.0.0.0:8080` in Docker), `-db` (path to the SQLite database file, default `./fin.db`), and `-samples` (path to the bundled sample CSV fixtures in `./testdata`).
2. **Idempotent Database Bootstrap**: `store.OpenSQLite` enables WAL mode, foreign-key enforcement, and applies the embedded `schema.sql`. `SeedDefaultCategories` populates a starter hierarchy only on an empty database, leaving existing user categories untouched.
3. **Hardened HTTP Server & Graceful Shutdown**: Wraps the router in `BrotliMiddleware(4)`, sets `ReadHeaderTimeout: 10 * time.Second` to guard against slow-header stalls, and listens for `SIGINT` / `SIGTERM` to drain in-flight requests cleanly via `httpServer.Shutdown` before closing SQLite.

```go cmd/fin/main.go
package main

import (
	"context"
	"flag"
	"log"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"fin/internal/store"
	"fin/internal/web"
)

func main() {
	addr := flag.String("addr", "127.0.0.1:8080", "HTTP listen address")
	dbPath := flag.String("db", "./fin.db", "Path to SQLite database file")
	sampleDir := flag.String("samples", "./testdata", "Directory containing sample UK CSV files")
	flag.Parse()

	st, err := store.OpenSQLite(*dbPath)
	if err != nil {
		log.Fatalf("open database: %v", err)
	}
	defer st.Close()

	if err := st.SeedDefaultCategories(context.Background()); err != nil {
		log.Fatalf("seed default categories: %v", err)
	}

	srv, err := web.NewServer(st, *sampleDir)
	if err != nil {
		log.Fatalf("initialize web server: %v", err)
	}

	httpServer := &http.Server{
		Addr:              *addr,
		Handler:           srv.Handler(),
		ReadHeaderTimeout: 10 * time.Second,
	}

	go func() {
		log.Printf("Fin listening on http://%s (db: %s)", *addr, *dbPath)
		if err := httpServer.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			log.Fatalf("http server error: %v", err)
		}
	}()

	stop := make(chan os.Signal, 1)
	signal.Notify(stop, os.Interrupt, syscall.SIGTERM)
	<-stop

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_ = httpServer.Shutdown(ctx)
	log.Println("Fin shut down cleanly.")
}
```

---

## 7.2 Persistence & Currency Tests (`internal/store/sqlite_test.go`)

```go internal/store/sqlite_test.go
package store_test

import (
	"context"
	"testing"

	"fin/internal/store"
)

func TestCurrencyHelpers(t *testing.T) {
	cases := []struct {
		raw  string
		want int64
	}{
		{"12.34", 1234},
		{"£1,234.56", 123456},
		{"-42.5", -4250},
		{"+100", 10000},
		{"0.05", 5},
		{"'19.99", 1999},
	}
	for _, tc := range cases {
		got, err := store.ParsePence(tc.raw)
		if err != nil {
			t.Fatalf("ParsePence(%q) unexpected error: %v", tc.raw, err)
		}
		if got != tc.want {
			t.Errorf("ParsePence(%q) = %d, want %d", tc.raw, got, tc.want)
		}
	}

	if got := store.FormatGBP(123456); got != "£1,234.56" {
		t.Errorf("FormatGBP(123456) = %q, want £1,234.56", got)
	}
	if got := store.FormatGBP(-505); got != "-£5.05" {
		t.Errorf("FormatGBP(-505) = %q, want -£5.05", got)
	}
}

func TestCategoryTreeCycleProtectionAndSplits(t *testing.T) {
	ctx := context.Background()
	st, err := store.OpenSQLite(":memory:")
	if err != nil {
		t.Fatalf("OpenSQLite: %v", err)
	}
	defer st.Close()

	food, err := st.CreateCategory(ctx, nil, "Food", "#2b7c2b")
	if err != nil {
		t.Fatalf("CreateCategory Food: %v", err)
	}
	groceries, err := st.CreateCategory(ctx, &food.ID, "Groceries", "#2b7c2b")
	if err != nil {
		t.Fatalf("CreateCategory Groceries: %v", err)
	}
	organic, err := st.CreateCategory(ctx, &groceries.ID, "Organic", "#2b7c2b")
	if err != nil {
		t.Fatalf("CreateCategory Organic: %v", err)
	}

	// Attempting to make Food a child of its descendant Organic must be rejected.
	if err := st.UpdateCategory(ctx, food.ID, &organic.ID, "Food", "#2b7c2b"); err == nil {
		t.Fatal("expected cycle detection error when moving Food under Organic, got nil")
	}

	// Deleting Food while it has children must be rejected.
	if err := st.DeleteCategory(ctx, food.ID); err == nil {
		t.Fatal("expected error deleting parent category with children")
	}

	// Verify transactional split validation.
	acct, err := st.EnsureAccount(ctx, "Lloyds Test", "lloyds", "30-94-51-12345678", "GBP")
	if err != nil {
		t.Fatalf("EnsureAccount: %v", err)
	}
	txID, inserted, err := st.InsertTransaction(ctx, store.Transaction{
		AccountID:   acct.ID,
		TxDate:      "2026-02-15",
		Description: "TESCO SUPERSTORE",
		AmountPence: 5000,
		DedupHash:   "hash-split-1",
	})
	if err != nil || !inserted {
		t.Fatalf("InsertTransaction: inserted=%v err=%v", inserted, err)
	}

	// Mismatched split sum (4900 != 5000) must fail.
	err = st.SetTransactionAllocations(ctx, txID, []store.Allocation{
		{CategoryID: groceries.ID, AmountPence: 3000},
		{CategoryID: organic.ID, AmountPence: 1900},
	})
	if err == nil {
		t.Fatal("expected error when split allocations do not sum to transaction total")
	}

	// Exact split sum (3000 + 2000 == 5000) must succeed.
	err = st.SetTransactionAllocations(ctx, txID, []store.Allocation{
		{CategoryID: groceries.ID, AmountPence: 3000, Memo: "Weekly food"},
		{CategoryID: organic.ID, AmountPence: 2000, Memo: "Fruit box"},
	})
	if err != nil {
		t.Fatalf("SetTransactionAllocations exact sum failed: %v", err)
	}

	got, err := st.GetTransaction(ctx, txID)
	if err != nil {
		t.Fatalf("GetTransaction: %v", err)
	}
	if !got.IsSplit() || len(got.Allocations) != 2 {
		t.Fatalf("expected 2 split allocations, got %+v", got.Allocations)
	}

	// Insert two more uncategorized transactions to verify CountTransactions and Limit/Offset pagination.
	for i, desc := range []string{"COFFEE ONE", "COFFEE TWO"} {
		if _, _, err := st.InsertTransaction(ctx, store.Transaction{
			AccountID:   acct.ID,
			TxDate:      "2026-02-1" + string(rune('1'+i)),
			Description: desc,
			AmountPence: 350,
			DedupHash:   "hash-page-" + desc,
		}); err != nil {
			t.Fatalf("InsertTransaction %s: %v", desc, err)
		}
	}
	total, err := st.CountTransactions(ctx, store.TransactionFilter{IncludeTransfers: true})
	if err != nil || total != 3 {
		t.Fatalf("CountTransactions all: got %d, err=%v", total, err)
	}
	uncat, err := st.CountTransactions(ctx, store.TransactionFilter{UncategorizedOnly: true, IncludeTransfers: false})
	if err != nil || uncat != 2 {
		t.Fatalf("CountTransactions uncategorized: got %d, err=%v", uncat, err)
	}
	// Dates in DESC order: 2026-02-15 (offset 0), 2026-02-12 COFFEE TWO (offset 1), 2026-02-11 COFFEE ONE (offset 2).
	page2, err := st.ListTransactions(ctx, store.TransactionFilter{IncludeTransfers: true, Limit: 1, Offset: 1})
	if err != nil || len(page2) != 1 || page2[0].Description != "COFFEE TWO" {
		t.Fatalf("ListTransactions Limit/Offset: got %+v, err=%v", page2, err)
	}

	// Verify sorting by date ASC and by amount ASC/DESC.
	byDateAsc, err := st.ListTransactions(ctx, store.TransactionFilter{IncludeTransfers: true, SortBy: "date", SortDir: "asc"})
	if err != nil || len(byDateAsc) != 3 || byDateAsc[0].TxDate != "2026-02-11" || byDateAsc[2].TxDate != "2026-02-15" {
		t.Fatalf("ListTransactions date ASC: got %+v, err=%v", byDateAsc, err)
	}
	byAmtDesc, err := st.ListTransactions(ctx, store.TransactionFilter{IncludeTransfers: true, SortBy: "amount", SortDir: "desc"})
	if err != nil || len(byAmtDesc) != 3 || byAmtDesc[0].AmountPence != 5000 {
		t.Fatalf("ListTransactions amount DESC: got %+v, err=%v", byAmtDesc, err)
	}
	byAmtAsc, err := st.ListTransactions(ctx, store.TransactionFilter{IncludeTransfers: true, SortBy: "amount", SortDir: "asc"})
	if err != nil || len(byAmtAsc) != 3 || byAmtAsc[0].AmountPence != 350 || byAmtAsc[2].AmountPence != 5000 {
		t.Fatalf("ListTransactions amount ASC: got %+v, err=%v", byAmtAsc, err)
	}
}
```

---

## 7.3 CSV Import & Deduplication Tests (`internal/importer/importer_test.go`)

```go internal/importer/importer_test.go
package importer_test

import (
	"context"
	"strings"
	"testing"

	"fin/internal/importer"
	"fin/internal/store"
)

func TestLloydsAndAmexImportWithDeduplicationAndRules(t *testing.T) {
	ctx := context.Background()
	st, err := store.OpenSQLite(":memory:")
	if err != nil {
		t.Fatalf("OpenSQLite: %v", err)
	}
	defer st.Close()

	coffee, err := st.CreateCategory(ctx, nil, "Coffee", "#6f4e37")
	if err != nil {
		t.Fatalf("CreateCategory: %v", err)
	}
	if _, err := st.CreateRule(ctx, store.Rule{
		Pattern:    "PRET A MANGER",
		CategoryID: &coffee.ID,
		Priority:   10,
	}); err != nil {
		t.Fatalf("CreateRule coffee: %v", err)
	}
	if _, err := st.CreateRule(ctx, store.Rule{
		Pattern:      "AMERICAN EXPRESS",
		Institution:  "lloyds",
		MarkTransfer: true,
		Priority:     5,
	}); err != nil {
		t.Fatalf("CreateRule transfer: %v", err)
	}

	// Lloyds CSV with UTF-8 BOM, leading apostrophe on sort code, debit & credit rows.
	lloydsCSV := "\ufeffTransaction Date,Transaction Type,Sort Code,Account Number,Transaction Description,Debit Amount,Credit Amount,Balance\r\n" +
		"10/02/2026,DD,'30-94-51,12345678,AMERICAN EXPRESS,412.60,,5148.05\r\n" +
		"25/02/2026,BGC,'30-94-51,12345678,SALARY,,3200.00,8348.05\r\n"

	sumL, err := importer.ImportCSV(ctx, st, "lloyds.csv", strings.NewReader(lloydsCSV))
	if err != nil {
		t.Fatalf("ImportCSV lloyds: %v", err)
	}
	if sumL.Format != importer.FormatLloyds || sumL.Imported != 2 || sumL.AutoTransfers != 1 {
		t.Fatalf("unexpected lloyds summary: %+v", sumL)
	}

	// Amex basic CSV with TWO identical same-day Pret purchases.
	amexCSV := "Date,Description,Amount\n" +
		"14/02/2026,PRET A MANGER LONDON,3.80\n" +
		"14/02/2026,PRET A MANGER LONDON,3.80\n" +
		"15/02/2026,REFUND,-5.00\n"

	sumA1, err := importer.ImportCSV(ctx, st, "amex.csv", strings.NewReader(amexCSV))
	if err != nil {
		t.Fatalf("ImportCSV amex first pass: %v", err)
	}
	if sumA1.Format != importer.FormatAmex || sumA1.Imported != 3 || sumA1.AutoCategorized != 2 {
		t.Fatalf("unexpected amex first summary: %+v", sumA1)
	}

	// Re-importing the exact same Amex CSV must skip all 3 rows as duplicates.
	sumA2, err := importer.ImportCSV(ctx, st, "amex.csv", strings.NewReader(amexCSV))
	if err != nil {
		t.Fatalf("ImportCSV amex second pass: %v", err)
	}
	if sumA2.Imported != 0 || sumA2.SkippedDupes != 3 {
		t.Fatalf("expected 0 imported / 3 skipped on re-import, got %+v", sumA2)
	}
}

func TestBarclaysImportStandardAndSplitWithSignInversionAndDedup(t *testing.T) {
	ctx := context.Background()
	st, err := store.OpenSQLite(":memory:")
	if err != nil {
		t.Fatalf("OpenSQLite: %v", err)
	}
	defer st.Close()

	groceries, err := st.CreateCategory(ctx, nil, "Groceries", "#107e3e")
	if err != nil {
		t.Fatalf("CreateCategory: %v", err)
	}
	if _, err := st.CreateRule(ctx, store.Rule{
		Pattern:     "TESCO STORES",
		Institution: "barclays",
		CategoryID:  &groceries.ID,
		Priority:    10,
	}); err != nil {
		t.Fatalf("CreateRule groceries: %v", err)
	}

	// Standard 6-column Barclays Online Banking CSV with BOM, CRLF, leading apostrophe,
	// negative debit, positive credit, tab/multi-space Memo padding, and identical same-day rows.
	barclaysStd := "\ufeffNumber,Date,Account,Amount,Subcategory,Memo\r\n" +
		",07/01/2026,'20-45-12 87654321,-48.90,PAYMENT,TESCO STORES\t\t4102   ON 06 JAN\r\n" +
		",07/01/2026,'20-45-12 87654321,-48.90,PAYMENT,TESCO STORES\t\t4102   ON 06 JAN\r\n" +
		"10042,29/01/2026,'20-45-12 87654321,250.00,CREDIT,FREELANCE   CONSULTING\r\n"

	sumB1, err := importer.ImportCSV(ctx, st, "barclays_std.csv", strings.NewReader(barclaysStd))
	if err != nil {
		t.Fatalf("ImportCSV barclays standard first pass: %v", err)
	}
	if sumB1.Format != importer.FormatBarclays || sumB1.Imported != 3 || sumB1.AutoCategorized != 2 {
		t.Fatalf("unexpected barclays standard summary: %+v", sumB1)
	}
	if sumB1.AccountName != "Barclays Bank (••••4321)" {
		t.Fatalf("unexpected barclays account name: %q", sumB1.AccountName)
	}

	// Verify sign inversion (Barclays -48.90 => +4890 spend; +250.00 => -25000 credit),
	// whitespace normalization, TxType, and Number reference.
	txs, err := st.ListTransactions(ctx, store.TransactionFilter{IncludeTransfers: true})
	if err != nil {
		t.Fatalf("ListTransactions: %v", err)
	}
	if len(txs) != 3 {
		t.Fatalf("expected 3 barclays transactions, got %d", len(txs))
	}
	// Ordered by date DESC: credit on 2026-01-29 first, then two debits on 2026-01-07.
	if txs[0].AmountPence != -25000 || txs[0].Description != "FREELANCE CONSULTING" || txs[0].TxType != "CREDIT" || txs[0].Reference != "10042" {
		t.Fatalf("unexpected barclays credit row: %+v", txs[0])
	}
	if txs[1].AmountPence != 4890 || txs[1].Description != "TESCO STORES 4102 ON 06 JAN" || txs[1].TxType != "PAYMENT" || txs[1].Institution != "barclays" {
		t.Fatalf("unexpected barclays debit row: %+v", txs[1])
	}

	// Re-importing the exact same standard CSV must skip all 3 rows as duplicates.
	sumB2, err := importer.ImportCSV(ctx, st, "barclays_std.csv", strings.NewReader(barclaysStd))
	if err != nil {
		t.Fatalf("ImportCSV barclays standard second pass: %v", err)
	}
	if sumB2.Imported != 0 || sumB2.SkippedDupes != 3 {
		t.Fatalf("expected 0 imported / 3 skipped on barclays re-import, got %+v", sumB2)
	}

	// Split debit/credit Barclays CSV variant (Money out / Money in / Balance).
	barclaysSplit := "Date,Type,Description,Money out,Money in,Balance\n" +
		"12/02/2026,DEB,TESCO STORES   EXPRESS,32.50,,1420.10\n" +
		"15/02/2026,BGC,CLIENT INVOICE,,500.00,1920.10\n"

	sumSplit, err := importer.ImportCSV(ctx, st, "barclays_split.csv", strings.NewReader(barclaysSplit))
	if err != nil {
		t.Fatalf("ImportCSV barclays split: %v", err)
	}
	if sumSplit.Format != importer.FormatBarclays || sumSplit.Imported != 2 || sumSplit.AutoCategorized != 1 {
		t.Fatalf("unexpected barclays split summary: %+v", sumSplit)
	}

	allTxs, err := st.ListTransactions(ctx, store.TransactionFilter{IncludeTransfers: true})
	if err != nil {
		t.Fatalf("ListTransactions after split: %v", err)
	}
	if len(allTxs) != 5 {
		t.Fatalf("expected 5 total barclays transactions, got %d", len(allTxs))
	}
	// Latest row: 2026-02-15 Money in 500.00 => -50000 pence, Balance 192010 pence.
	if allTxs[0].AmountPence != -50000 || allTxs[0].BalancePence == nil || *allTxs[0].BalancePence != 192010 {
		t.Fatalf("unexpected barclays split inflow row: %+v", allTxs[0])
	}
	// Second latest: 2026-02-12 Money out 32.50 => +3250 pence.
	if allTxs[1].AmountPence != 3250 || allTxs[1].Description != "TESCO STORES EXPRESS" {
		t.Fatalf("unexpected barclays split outflow row: %+v", allTxs[1])
	}
}
```

---

## 7.4 Hierarchical Reporting & Chart JSON Tests (`internal/report/report_test.go`)

```go internal/report/report_test.go
package report_test

import (
	"encoding/json"
	"testing"

	"fin/internal/report"
	"fin/internal/store"
)

func TestTreeRollupAndGoogleChartsJSON(t *testing.T) {
	foodID := int64(1)
	grocID := int64(2)
	coffeeID := int64(3)

	cats := []store.Category{
		{ID: foodID, Name: "Food", Color: "#2b7c2b"},
		{ID: grocID, ParentID: &foodID, Name: "Groceries", Color: "#3c9d3c"},
		{ID: coffeeID, ParentID: &foodID, Name: "Coffee", Color: "#6f4e37"},
	}

	txs := []store.Transaction{
		{
			ID: 10, TxDate: "2026-01-12", Description: "TESCO", AmountPence: 10000,
			Allocations: []store.Allocation{
				{CategoryID: grocID, CategoryName: "Groceries", AmountPence: 8000},
				{CategoryID: coffeeID, CategoryName: "Coffee", AmountPence: 2000},
			},
		},
		{
			ID: 11, TxDate: "2026-01-15", Description: "AMEX PAYMENT", AmountPence: 40000,
			IsTransfer: true,
		},
	}

	rep := report.Build(cats, txs, foodID)

	if rep.TotalSpendPence != 10000 {
		t.Errorf("TotalSpendPence = %d, want 10000 (transfer must be excluded)", rep.TotalSpendPence)
	}
	if rep.TransfersCount != 1 || rep.TransfersPence != 40000 {
		t.Errorf("unexpected transfer totals: count=%d pence=%d", rep.TransfersCount, rep.TransfersPence)
	}
	if rep.SelectedCategory == nil || rep.SelectedCategory.SubtreePence != 10000 {
		t.Fatalf("expected Food subtree total 10000, got %+v", rep.SelectedCategory)
	}
	if len(rep.SelectedItems) != 2 || rep.SelectedItemsTotalPence != 10000 {
		t.Errorf("expected 2 itemized split lines totalling 10000, got len=%d total=%d", len(rep.SelectedItems), rep.SelectedItemsTotalPence)
	}

	var pie [][]any
	if err := json.Unmarshal([]byte(rep.PieChartDataJSON), &pie); err != nil {
		t.Fatalf("invalid PieChartDataJSON: %v", err)
	}
	if len(pie) < 3 {
		t.Errorf("expected header + 2 child slices in drill-down pie chart, got %v", pie)
	}

	var monthly [][]any
	if err := json.Unmarshal([]byte(rep.MonthlyChartDataJSON), &monthly); err != nil {
		t.Fatalf("invalid MonthlyChartDataJSON: %v", err)
	}
	if len(monthly) != 2 {
		t.Errorf("expected header + 1 month row, got %v", monthly)
	}
}
```

---

## 7.5 Web Server, Brotli & Datastar SSE Tests (`internal/web/server_test.go`)

This end-to-end integration test exercises the real HTTP stack with Go's automatic decompression **disabled** (`DisableCompression: true`) so we explicitly verify `Content-Encoding: br` and valid Brotli end-of-stream termination on every response:

1. Initial `GET /` returns valid **Brotli-compressed** HTML containing `#app` and the `<ui5-shellbar>` UI5 shell.
2. Datastar actions (`POST /categories`, multipart `POST /import` for both Amex and Barclays CSVs) return **Brotli-compressed** `text/event-stream` responses containing `event: datastar-patch-elements` that regenerate `<div id="app">`.
3. `GET /app` with Datastar signals (`uncategorizedOnly=true`, `includeTransfers=false`, `txSortBy=amount`, `txSortDir=asc`) verifies filter checkboxes, echoed signals, `<ui5-table-virtualizer>`, and ascending amount ordering.
4. `GET /transactions/range?first=0&last=2` verifies the targeted virtualizer range endpoint returns a valid `#tbl-transactions` morph with `position="0"`.

```go internal/web/server_test.go
package web_test

import (
	"bytes"
	"context"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/andybalholm/brotli"

	"fin/internal/store"
	"fin/internal/web"
)

func readBrotliBody(t *testing.T, resp *http.Response) string {
	t.Helper()
	if got := resp.Header.Get("Content-Encoding"); got != "br" {
		t.Fatalf("expected Content-Encoding: br, got %q", got)
	}
	raw, err := io.ReadAll(brotli.NewReader(resp.Body))
	if err != nil {
		t.Fatalf("brotli decompress failed: %v", err)
	}
	return string(raw)
}

func TestBrotliInitialPageAndDatastarFullMorphSSE(t *testing.T) {
	ctx := context.Background()
	st, err := store.OpenSQLite(":memory:")
	if err != nil {
		t.Fatalf("OpenSQLite: %v", err)
	}
	defer st.Close()
	if err := st.SeedDefaultCategories(ctx); err != nil {
		t.Fatalf("SeedDefaultCategories: %v", err)
	}

	srv, err := web.NewServer(st, "../../testdata")
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	// Disable automatic decompression in Go's http.Client so we can assert Content-Encoding: br explicitly.
	client := &http.Client{
		Transport: &http.Transport{DisableCompression: true},
	}

	// 1. Initial GET / with Brotli
	req, _ := http.NewRequest("GET", ts.URL+"/", nil)
	req.Header.Set("Accept-Encoding", "br")
	resp, err := client.Do(req)
	if err != nil {
		t.Fatalf("GET /: %v", err)
	}
	body := readBrotliBody(t, resp)
	resp.Body.Close()

	if !strings.Contains(body, `id="app"`) || !strings.Contains(body, `<ui5-shellbar`) {
		t.Fatalf("initial HTML missing expected Fin UI5 shell")
	}

	// 2. Datastar SSE POST /categories (full-page Brotli morph)
	catPayload := `{"tab":"categories","newCatName":"Veterinary","newCatParentId":0,"newCatColor":"#cc3300"}`
	reqCat, _ := http.NewRequest("POST", ts.URL+"/categories", strings.NewReader(catPayload))
	reqCat.Header.Set("Accept-Encoding", "br")
	reqCat.Header.Set("Content-Type", "application/json")
	reqCat.Header.Set("Datastar-Request", "true")
	respCat, err := client.Do(reqCat)
	if err != nil {
		t.Fatalf("POST /categories: %v", err)
	}
	sseText := readBrotliBody(t, respCat)
	respCat.Body.Close()

	if ct := respCat.Header.Get("Content-Type"); !strings.Contains(ct, "text/event-stream") {
		t.Fatalf("expected text/event-stream, got %q", ct)
	}
	if !strings.Contains(sseText, "event: datastar-patch-elements") || !strings.Contains(sseText, "Veterinary") {
		t.Fatalf("expected full-page Datastar SSE patch containing new category, got:\n%s", sseText[:min(500, len(sseText))])
	}

	// 3. Multipart CSV upload via POST /import
	var formBuf bytes.Buffer
	mw := multipart.NewWriter(&formBuf)
	fw, _ := mw.CreateFormFile("csvfile", "amex.csv")
	_, _ = fw.Write([]byte("Date,Description,Amount\n14/02/2026,PRET A MANGER,3.80\n"))
	mw.Close()

	reqImp, _ := http.NewRequest("POST", ts.URL+"/import", &formBuf)
	reqImp.Header.Set("Accept-Encoding", "br")
	reqImp.Header.Set("Content-Type", mw.FormDataContentType())
	reqImp.Header.Set("Datastar-Request", "true")
	respImp, err := client.Do(reqImp)
	if err != nil {
		t.Fatalf("POST /import: %v", err)
	}
	impSSE := readBrotliBody(t, respImp)
	respImp.Body.Close()

	if !strings.Contains(impSSE, "Imported 1 new transactions") {
		t.Fatalf("expected import confirmation in SSE morph, got:\n%s", impSSE[:min(500, len(impSSE))])
	}

	// 3b. Multipart Barclays CSV upload via POST /import
	var barclaysBuf bytes.Buffer
	mwB := multipart.NewWriter(&barclaysBuf)
	fwB, _ := mwB.CreateFormFile("csvfile", "barclays.csv")
	_, _ = fwB.Write([]byte("Number,Date,Account,Amount,Subcategory,Memo\n,07/01/2026,20-45-12 87654321,-48.90,PAYMENT,TESCO STORES 4102\n"))
	mwB.Close()

	reqBarclays, _ := http.NewRequest("POST", ts.URL+"/import", &barclaysBuf)
	reqBarclays.Header.Set("Accept-Encoding", "br")
	reqBarclays.Header.Set("Content-Type", mwB.FormDataContentType())
	reqBarclays.Header.Set("Datastar-Request", "true")
	respBarclays, err := client.Do(reqBarclays)
	if err != nil {
		t.Fatalf("POST /import (barclays): %v", err)
	}
	barclaysSSE := readBrotliBody(t, respBarclays)
	respBarclays.Body.Close()

	if !strings.Contains(barclaysSSE, "Imported 1 new transactions from barclays.csv (BARCLAYS)") {
		t.Fatalf("expected Barclays import confirmation in SSE morph, got:\n%s", barclaysSSE[:min(600, len(barclaysSSE))])
	}

	// 4. Checkbox filter toggling & sorting via GET /app (uncategorizedOnly=true, includeTransfers=false, sort by amount asc)
	q := url.Values{}
	q.Set("datastar", `{"tab":"transactions","uncategorizedOnly":true,"includeTransfers":false,"txSortBy":"amount","txSortDir":"asc"}`)
	reqChk, _ := http.NewRequest("GET", ts.URL+"/app?"+q.Encode(), nil)
	reqChk.Header.Set("Accept-Encoding", "br")
	reqChk.Header.Set("Datastar-Request", "true")
	respChk, err := client.Do(reqChk)
	if err != nil {
		t.Fatalf("GET /app: %v", err)
	}
	chkSSE := readBrotliBody(t, respChk)
	respChk.Body.Close()

	if !strings.Contains(chkSSE, `id="filter-uncategorized"`) || !strings.Contains(chkSSE, `id="filter-transfers"`) {
		t.Fatalf("expected filter checkboxes in transactions SSE morph")
	}
	if !strings.Contains(chkSSE, `id="tbl-transactions"`) || !strings.Contains(chkSSE, `<ui5-table-virtualizer`) || !strings.Contains(chkSSE, `<ui5-table-row`) {
		t.Fatalf("expected virtualized ui5 transactions table in SSE morph")
	}
	if !strings.Contains(chkSSE, `"uncategorizedOnly":true,"includeTransfers":false`) || !strings.Contains(chkSSE, `"txSortBy":"amount","txSortDir":"asc"`) {
		t.Fatalf("expected checkbox and sort signals echoed in SSE patch, got:\n%s", chkSSE[:min(600, len(chkSSE))])
	}
	if idxPret, idxTesco := strings.Index(chkSSE, "PRET A MANGER"), strings.Index(chkSSE, "TESCO STORES 4102"); idxPret < 0 || idxTesco < 0 || idxPret > idxTesco {
		t.Fatalf("expected amount ASC ordering (PRET £3.80 before TESCO £48.90), got idxPret=%d idxTesco=%d", idxPret, idxTesco)
	}

	// 5. Virtualizer viewport range endpoint GET /transactions/range
	qRange := url.Values{}
	qRange.Set("first", "0")
	qRange.Set("last", "2")
	qRange.Set("datastar", `{"tab":"transactions","txSortBy":"amount","txSortDir":"asc"}`)
	reqRange, _ := http.NewRequest("GET", ts.URL+"/transactions/range?"+qRange.Encode(), nil)
	reqRange.Header.Set("Accept-Encoding", "br")
	reqRange.Header.Set("Datastar-Request", "true")
	respRange, err := client.Do(reqRange)
	if err != nil {
		t.Fatalf("GET /transactions/range: %v", err)
	}
	rangeSSE := readBrotliBody(t, respRange)
	respRange.Body.Close()

	if !strings.Contains(rangeSSE, `id="tbl-transactions"`) || !strings.Contains(rangeSSE, `position="0"`) {
		t.Fatalf("expected virtualized table range patch, got:\n%s", rangeSSE[:min(600, len(rangeSSE))])
	}
}
```

---

## 7.6 Closing the Loop: Literate Verification in LLM-Assisted Engineering

Each automated test suite in this chapter directly enforces the domain and architectural invariants explained in Chapters 1–6:

| Chapter & Invariant | Automated Guardrail |
| :--- | :--- |
| **Ch. 1** — Zero prose/code drift, clean tangling | `make verify-tangle` (deterministic `lmt` run with 0 warnings) |
| **Ch. 2** — Exact integer-pence parsing, cycle-safe category tree, penny-exact splits, deterministic sorting & windowing | `internal/store/sqlite_test.go` (`TestCurrencyHelpers`, `TestCategoryTreeCycleProtectionAndSplits`) |
| **Ch. 3** — Lloyds, Barclays (standard + split), & Amex auto-detection, sign normalization, occurrence-indexed dedup | `internal/importer/importer_test.go` (`TestLloydsAndAmexImportWithDeduplicationAndRules`, `TestBarclaysImportStandardAndSplitWithSignInversionAndDedup`) |
| **Ch. 4** — Recursive subtree roll-up, transfer exclusion, drill-down Google Charts JSON | `internal/report/report_test.go` (`TestTreeRollupAndGoogleChartsJSON`) |
| **Ch. 5 & 6** — Streaming Brotli EOS framing, Datastar full-page & virtualizer range SSE morphs, compiled `quicktemplate` views | `internal/web/server_test.go` (`TestBrotliInitialPageAndDatastarFullMorphSSE`) + `go tool qtc` + `go vet` + `go test -race` |

When humans and LLMs collaborate inside a literate codebase backed by this verification pipeline, every new capability—from adding Barclays CSV support to migrating templates from `html/template` to `quicktemplate` or switching tables to `<ui5-table-virtualizer>`—lives in one coherent story that can be read like a book, compiled with one command, and trusted to match reality.

---

[← Chapter 6: Frontend UI & Asset Packaging](06-Frontend-UI-and-Packaging.md) | [Contents](../README.md)
