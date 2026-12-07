//line docs/07-Application-Entry-and-Tests.md:80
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
