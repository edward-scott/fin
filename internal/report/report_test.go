//line docs/07-Application-Entry-and-Tests.md:416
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
