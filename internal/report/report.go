//line docs/04-Categorization-and-Reporting.md:196
package report

import (
	"encoding/json"
	"fmt"
	"sort"

	"fin/internal/store"
)

// CategoryNode represents a node in the rolled-up category hierarchy.
type CategoryNode struct {
	Category     store.Category
	Depth        int
	FullPath     string
	DirectPence  int64
	SubtreePence int64
	DirectCount  int
	SubtreeCount int
	SharePct     float64
	Children     []*CategoryNode
}

// CategoryOption is a flat tree-ordered entry used in UI dropdown selectors.
type CategoryOption struct {
	ID       int64
	Name     string
	FullPath string
	Depth    int
	Color    string
}

// ItemLine represents a single categorized (or split) cost line item for tabulation.
type ItemLine struct {
	TransactionID int64
	TxDate        string
	AccountName   string
	Institution   string
	Description   string
	Memo          string
	CategoryID    int64
	CategoryPath  string
	CategoryColor string
	AmountPence   int64
	IsSplit       bool
}

// Summary contains all rolled-up totals, itemized category tables, and Google Chart JSON payloads.
type Summary struct {
	TotalSpendPence         int64
	TotalCreditsPence       int64
	NetSpendPence           int64
	UncategorizedPence      int64
	UncategorizedCount      int
	TransfersCount          int
	TransfersPence          int64
	Roots                   []*CategoryNode
	FlatTree                []*CategoryNode
	CategoryOptions         []CategoryOption
	SelectedCategory        *CategoryNode
	SelectedItems           []ItemLine
	SelectedItemsTotalPence int64
	PieChartTitle           string
	PieChartDataJSON        string
	PieChartOptionsJSON     string
	MonthlyChartDataJSON    string
	MonthlyChartOptionsJSON string
}

// Build computes the complete hierarchical financial report for the supplied categories and transactions.
// Transactions should include transfers so the report can accurately display how many transfers were excluded.
func Build(categories []store.Category, transactions []store.Transaction, selectedCategoryID int64) Summary {
	roots, byID, flat, options := BuildTree(categories)

	var sum Summary
	sum.Roots = roots
	sum.FlatTree = flat
	sum.CategoryOptions = options

	type monthBucket struct {
		spendPence   int64
		creditsPence int64
	}
	months := make(map[string]*monthBucket)

	// Accumulate transaction KPIs, monthly buckets, and direct category totals.
	for _, tx := range transactions {
		if tx.IsTransfer {
			sum.TransfersCount++
			sum.TransfersPence += abs64(tx.AmountPence)
			continue
		}

		monthKey := tx.TxDate
		if len(monthKey) >= 7 {
			monthKey = monthKey[:7] // YYYY-MM
		}
		mb := months[monthKey]
		if mb == nil {
			mb = &monthBucket{}
			months[monthKey] = mb
		}

		if tx.AmountPence >= 0 {
			sum.TotalSpendPence += tx.AmountPence
			mb.spendPence += tx.AmountPence
		} else {
			sum.TotalCreditsPence += -tx.AmountPence
			mb.creditsPence += -tx.AmountPence
		}

		if len(tx.Allocations) == 0 {
			sum.UncategorizedCount++
			sum.UncategorizedPence += tx.AmountPence
			continue
		}

		for _, a := range tx.Allocations {
			if node, ok := byID[a.CategoryID]; ok {
				node.DirectPence += a.AmountPence
				node.DirectCount++
			}
		}
	}
	sum.NetSpendPence = sum.TotalSpendPence - sum.TotalCreditsPence

	// Post-order roll-up: each node's SubtreePence = DirectPence + sum(children.SubtreePence).
	for _, r := range roots {
		rollupNode(r)
	}

	// Calculate percentage share of positive spending across nodes.
	var positiveTotal int64
	for _, r := range roots {
		if r.SubtreePence > 0 {
			positiveTotal += r.SubtreePence
		}
	}
	if sum.UncategorizedPence > 0 {
		positiveTotal += sum.UncategorizedPence
	}
	if positiveTotal > 0 {
		for _, n := range flat {
			if n.SubtreePence > 0 {
				n.SharePct = float64(n.SubtreePence) * 100.0 / float64(positiveTotal)
			}
		}
	}

	// Build selected category subtree filter and itemized cost table.
	selectedSet := make(map[int64]bool)
	if selectedCategoryID > 0 {
		if node, ok := byID[selectedCategoryID]; ok {
			sum.SelectedCategory = node
			for _, id := range CollectSubtreeIDs(node) {
				selectedSet[id] = true
			}
		}
	}

	for _, tx := range transactions {
		if tx.IsTransfer {
			continue
		}
		for _, a := range tx.Allocations {
			if len(selectedSet) > 0 && !selectedSet[a.CategoryID] {
				continue
			}
			path := a.CategoryName
			color := a.CategoryColor
			if node, ok := byID[a.CategoryID]; ok {
				path = node.FullPath
				color = node.Category.Color
			}
			sum.SelectedItems = append(sum.SelectedItems, ItemLine{
				TransactionID: tx.ID,
				TxDate:        tx.TxDate,
				AccountName:   tx.AccountName,
				Institution:   tx.Institution,
				Description:   tx.Description,
				Memo:          a.Memo,
				CategoryID:    a.CategoryID,
				CategoryPath:  path,
				CategoryColor: color,
				AmountPence:   a.AmountPence,
				IsSplit:       tx.IsSplit(),
			})
			sum.SelectedItemsTotalPence += a.AmountPence
		}
	}

//line docs/04-Categorization-and-Reporting.md:488
		// 1. Category Pie/Donut Chart (supports automatic drill-down into selected parent category)
		pieRows := [][]any{{"Category", "Cost (£)"}}
		var pieColors []string
		pieTitle := "Spending by Top-Level Category (£)"

		if sum.SelectedCategory != nil && len(sum.SelectedCategory.Children) > 0 {
			pieTitle = fmt.Sprintf("Breakdown: %s (£)", sum.SelectedCategory.FullPath)
			if sum.SelectedCategory.DirectPence > 0 {
				pieRows = append(pieRows, []any{
					sum.SelectedCategory.Category.Name + " (Direct)",
					float64(sum.SelectedCategory.DirectPence) / 100.0,
				})
				pieColors = append(pieColors, sum.SelectedCategory.Category.Color)
			}
			for _, ch := range sum.SelectedCategory.Children {
				if ch.SubtreePence > 0 {
					pieRows = append(pieRows, []any{
						ch.Category.Name,
						float64(ch.SubtreePence) / 100.0,
					})
					pieColors = append(pieColors, ch.Category.Color)
				}
			}
		} else if sum.SelectedCategory != nil {
			pieTitle = fmt.Sprintf("Selected Category: %s (£)", sum.SelectedCategory.FullPath)
			if sum.SelectedCategory.SubtreePence > 0 {
				pieRows = append(pieRows, []any{
					sum.SelectedCategory.Category.Name,
					float64(sum.SelectedCategory.SubtreePence) / 100.0,
				})
				pieColors = append(pieColors, sum.SelectedCategory.Category.Color)
			}
		} else {
			for _, r := range roots {
				if r.SubtreePence > 0 {
					pieRows = append(pieRows, []any{
						r.Category.Name,
						float64(r.SubtreePence) / 100.0,
					})
					pieColors = append(pieColors, r.Category.Color)
				}
			}
			if sum.UncategorizedPence > 0 {
				pieRows = append(pieRows, []any{
					"Uncategorized",
					float64(sum.UncategorizedPence) / 100.0,
				})
				pieColors = append(pieColors, "#9ea8b2")
			}
		}

		if len(pieRows) == 1 {
			pieRows = append(pieRows, []any{"No spending data", 0.01})
			pieColors = []string{"#d9e0e6"}
		}

		sum.PieChartTitle = pieTitle
		pieDataBytes, _ := json.Marshal(pieRows)
		sum.PieChartDataJSON = string(pieDataBytes)

		pieOpts := map[string]any{
			"pieHole":         0.42,
			"chartArea":       map[string]any{"width": "90%", "height": "82%"},
			"legend":          map[string]any{"position": "right"},
			"backgroundColor": "transparent",
			"colors":          pieColors,
		}
		pieOptsBytes, _ := json.Marshal(pieOpts)
		sum.PieChartOptionsJSON = string(pieOptsBytes)

		// 2. Monthly Spending vs. Credits Column Chart
		monthKeys := make([]string, 0, len(months))
		for k := range months {
			monthKeys = append(monthKeys, k)
		}
		sort.Strings(monthKeys)

		monthlyRows := [][]any{{"Month", "Spending (£)", "Credits / Income (£)"}}
		for _, k := range monthKeys {
			mb := months[k]
			monthlyRows = append(monthlyRows, []any{
				k,
				float64(mb.spendPence) / 100.0,
				float64(mb.creditsPence) / 100.0,
			})
		}
		if len(monthlyRows) == 1 {
			monthlyRows = append(monthlyRows, []any{"No data", 0, 0})
		}

		monthlyDataBytes, _ := json.Marshal(monthlyRows)
		sum.MonthlyChartDataJSON = string(monthlyDataBytes)

		monthlyOpts := map[string]any{
			"chartArea":       map[string]any{"width": "82%", "height": "72%"},
			"legend":          map[string]any{"position": "top"},
			"backgroundColor": "transparent",
			"colors":          []string{"#0a6ed1", "#107e3e"},
			"vAxis":           map[string]any{"format": "£#,##0"},
		}
		monthlyOptsBytes, _ := json.Marshal(monthlyOpts)
		sum.MonthlyChartOptionsJSON = string(monthlyOptsBytes)
//line docs/04-Categorization-and-Reporting.md:388

	return sum
}

// BuildTree constructs the hierarchical category tree and pre-order flat lists.
func BuildTree(categories []store.Category) ([]*CategoryNode, map[int64]*CategoryNode, []*CategoryNode, []CategoryOption) {
	byID := make(map[int64]*CategoryNode, len(categories))
	for _, c := range categories {
		byID[c.ID] = &CategoryNode{Category: c}
	}

	var roots []*CategoryNode
	for _, c := range categories {
		node := byID[c.ID]
		if c.ParentID != nil && *c.ParentID > 0 {
			if parent, ok := byID[*c.ParentID]; ok {
				parent.Children = append(parent.Children, node)
				continue
			}
		}
		roots = append(roots, node)
	}

	var flat []*CategoryNode
	var options []CategoryOption
	var walk func(nodes []*CategoryNode, depth int, prefix string)
	walk = func(nodes []*CategoryNode, depth int, prefix string) {
		sort.SliceStable(nodes, func(i, j int) bool {
			if nodes[i].Category.SortOrder != nodes[j].Category.SortOrder {
				return nodes[i].Category.SortOrder < nodes[j].Category.SortOrder
			}
			return nodes[i].Category.Name < nodes[j].Category.Name
		})
		for _, n := range nodes {
			n.Depth = depth
			if prefix == "" {
				n.FullPath = n.Category.Name
			} else {
				n.FullPath = prefix + " > " + n.Category.Name
			}
			flat = append(flat, n)
			options = append(options, CategoryOption{
				ID:       n.Category.ID,
				Name:     n.Category.Name,
				FullPath: n.FullPath,
				Depth:    depth,
				Color:    n.Category.Color,
			})
			walk(n.Children, depth+1, n.FullPath)
		}
	}
	walk(roots, 0, "")
	return roots, byID, flat, options
}

// SubtreeIDsForCategory returns targetID plus all descendant category IDs.
func SubtreeIDsForCategory(categories []store.Category, targetID int64) []int64 {
	_, byID, _, _ := BuildTree(categories)
	node, ok := byID[targetID]
	if !ok {
		return nil
	}
	return CollectSubtreeIDs(node)
}

// CollectSubtreeIDs returns the ID of node and every descendant beneath it.
func CollectSubtreeIDs(node *CategoryNode) []int64 {
	ids := []int64{node.Category.ID}
	for _, ch := range node.Children {
		ids = append(ids, CollectSubtreeIDs(ch)...)
	}
	return ids
}

func rollupNode(n *CategoryNode) {
	n.SubtreePence = n.DirectPence
	n.SubtreeCount = n.DirectCount
	for _, ch := range n.Children {
		rollupNode(ch)
		n.SubtreePence += ch.SubtreePence
		n.SubtreeCount += ch.SubtreeCount
	}
}

func abs64(v int64) int64 {
	if v < 0 {
		return -v
	}
	return v
}
