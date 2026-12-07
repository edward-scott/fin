[← Chapter 6: Frontend UI & Asset Packaging](06-Frontend-UI-and-Packaging.md) | [Contents](../README.md)

# Chapter 7: Application Entry Point & Test Suite

In this final chapter we assemble the executable entry point (`cmd/fin/main.go`) and build a thorough automated test suite verifying every layer of Fin: SQLite persistence and tree cycle safety, Lloyds and Amex CSV parsing and deduplication, hierarchical reporting and Google Charts JSON serialization, Brotli compression, and Datastar SSE full-page morphing.

---

## 7.1 CLI Entry Point (`cmd/fin/main.go`)

The entry point parses CLI flags, opens the SQLite database, seeds starter categories on a fresh database, and serves the Brotli-compressed HTTP server with graceful `SIGINT`/`SIGTERM` shutdown.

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

This integration test verifies both core web requirements end-to-end:
1. Initial `GET /` with `Accept-Encoding: br` returns valid **Brotli-compressed** HTML containing the UI5 shell, `<google-chart>`, and Datastar app container.
2. Datastar actions (`GET /app`, `POST /categories`, `POST /import`) return **Brotli-compressed** `text/event-stream` responses containing `event: datastar-patch-elements` that regenerate the complete `<div id="app"` shell.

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

	// 4. Checkbox filter toggling via GET /app (uncategorizedOnly=true, includeTransfers=false)
	q := url.Values{}
	q.Set("datastar", `{"tab":"transactions","uncategorizedOnly":true,"includeTransfers":false}`)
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
	if !strings.Contains(chkSSE, `"uncategorizedOnly":true,"includeTransfers":false`) {
		t.Fatalf("expected checkbox signals echoed in SSE patch, got:\n%s", chkSSE[:min(600, len(chkSSE))])
	}
}
```

---

[← Chapter 6: Frontend UI & Asset Packaging](06-Frontend-UI-and-Packaging.md) | [Contents](../README.md)
