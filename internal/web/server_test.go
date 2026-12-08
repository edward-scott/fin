//line docs/07-Application-Entry-and-Tests.md:500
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
