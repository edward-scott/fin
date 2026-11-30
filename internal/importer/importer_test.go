//line docs/07-Application-Entry-and-Tests.md:199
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
