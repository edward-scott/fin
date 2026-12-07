//line docs/07-Application-Entry-and-Tests.md:239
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
