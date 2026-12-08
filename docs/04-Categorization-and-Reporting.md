[← Chapter 3: CSV Import Engine](03-CSV-Import.md) | [Contents](../README.md) | [Next: Web Server, Datastar & Brotli →](05-Web-Server-and-Datastar.md)

# Chapter 4: Categorization Rules & Hierarchical Reporting

Once bank and card statements are imported into SQLite, two domain engines turn raw ledger entries into insight:

1. The **Auto-Categorization Rule Engine** (`internal/rules`), which matches transaction descriptions using case-insensitive keywords or regular expressions in priority order—both assigning categories and flagging inter-account transfers.
2. The **Hierarchical Reporting Engine** (`internal/report`), which assembles the user's category tree, recursively rolls up direct and subtree costs, tabulates every line item belonging to a category, and emits Google Charts JSON DataTables.

---

## 4.1 Auto-Categorization Rule Engine

Rules are evaluated strictly in ascending `Priority` order (lowest number wins first—first match wins). Each rule may optionally restrict matching to a single institution (`"lloyds"`, `"barclays"`, or `"amex"`), and may assign a category, flag the transaction as a transfer (`MarkTransfer`), or both.

Two practical design choices make rule execution fast and resilient:

- **Compile Once, Evaluate Many**: `Compile()` pre-lowercases keyword patterns and pre-compiles case-insensitive `(?i)` regular expressions into `[]CompiledRule` once before scanning hundreds or thousands of rows (during CSV import or when clicking *Apply Rules Now*).
- **Graceful Degradation**: Although `ValidatePattern` rejects invalid regular expressions when creating a rule through the UI, `Compile()` also skips any malformed regex safely rather than aborting a bank statement import.
- **Scoped Transfer Detection**: Restricting a rule by institution prevents accidental false matches—for example, matching `"AMERICAN EXPRESS"` on `"lloyds"` flags the Direct Debit bill payment as a transfer without affecting an unrelated transaction on another card.

```go internal/rules/engine.go
package rules

import (
	"context"
	"fmt"
	"regexp"
	"strings"

	"fin/internal/store"
)

// CompiledRule holds a stored rule paired with a precompiled regular expression when IsRegex is true.
type CompiledRule struct {
	Rule  store.Rule
	Regex *regexp.Regexp
	Lower string
}

// Compile prepares stored rules for fast repeated evaluation across hundreds of transactions.
func Compile(rules []store.Rule) []CompiledRule {
	out := make([]CompiledRule, 0, len(rules))
	for _, r := range rules {
		cr := CompiledRule{
			Rule:  r,
			Lower: strings.ToLower(r.Pattern),
		}
		if r.IsRegex {
			expr := r.Pattern
			if !strings.HasPrefix(expr, "(?i)") {
				expr = "(?i)" + expr
			}
			re, err := regexp.Compile(expr)
			if err != nil {
				// Skip malformed regex gracefully instead of crashing import.
				continue
			}
			cr.Regex = re
		}
		out = append(out, cr)
	}
	return out
}

// ValidatePattern verifies that a rule pattern is non-empty and, if regex, compiles cleanly.
func ValidatePattern(pattern string, isRegex bool) error {
	pattern = strings.TrimSpace(pattern)
	if pattern == "" {
		return fmt.Errorf("pattern cannot be empty")
	}
	if isRegex {
		if _, err := regexp.Compile("(?i)" + pattern); err != nil {
			return fmt.Errorf("invalid regular expression: %w", err)
		}
	}
	return nil
}

// Evaluate returns the first matching rule for an institution and description, or nil.
func Evaluate(compiled []CompiledRule, institution, description string) *store.Rule {
	inst := strings.ToLower(strings.TrimSpace(institution))
	descLower := strings.ToLower(description)

	for i := range compiled {
		cr := &compiled[i]
		if cr.Rule.Institution != "" && cr.Rule.Institution != inst {
			continue
		}
		matched := false
		if cr.Rule.IsRegex {
			if cr.Regex != nil {
				matched = cr.Regex.MatchString(description)
			}
		} else {
			matched = strings.Contains(descLower, cr.Lower)
		}
		if matched {
			r := cr.Rule
			return &r
		}
	}
	return nil
}

// ApplyStats summarizes a batch execution of rules against uncategorized transactions.
type ApplyStats struct {
	Checked         int
	Categorized     int
	MarkedTransfers int
}

// ApplyToUncategorized evaluates all stored rules against every uncategorized non-transfer transaction.
func ApplyToUncategorized(ctx context.Context, st store.Store) (ApplyStats, error) {
	var stats ApplyStats
	storedRules, err := st.ListRules(ctx)
	if err != nil {
		return stats, err
	}
	compiled := Compile(storedRules)
	if len(compiled) == 0 {
		return stats, nil
	}

	txs, err := st.ListTransactions(ctx, store.TransactionFilter{
		UncategorizedOnly: true,
		IncludeTransfers:  false,
	})
	if err != nil {
		return stats, err
	}

	for _, tx := range txs {
		stats.Checked++
		matched := Evaluate(compiled, tx.Institution, tx.Description)
		if matched == nil {
			continue
		}
		if matched.MarkTransfer {
			if err := st.SetTransactionTransfer(ctx, tx.ID, true); err != nil {
				return stats, err
			}
			stats.MarkedTransfers++
		}
		if matched.CategoryID != nil && *matched.CategoryID > 0 {
			if err := st.SetTransactionCategory(ctx, tx.ID, *matched.CategoryID); err != nil {
				return stats, err
			}
			stats.Categorized++
		}
	}
	return stats, nil
}
```

---

## 4.2 Hierarchical Category Tree & Cost Tabulation

Given the flat slice of categories and the filtered transactions from SQLite, `report.Build` computes every KPI, tree total, itemized table, and chart payload in a deterministic three-pass pipeline:

```mermaid
flowchart TB
    In["SQLite Categories + Filtered Transactions (incl. Transfers)"]
    P1["Pass 1: BuildTree (Link parent_id, sort siblings, build FullPath & FlatTree)"]
    P2["Pass 2: Accumulate KPIs, Monthly Buckets & Direct Category Totals"]
    P3["Pass 3: Post-Order DFS Roll-Up (SubtreePence = DirectPence + sum of children)"]
    P4["Pass 4: CollectSubtreeIDs -> SelectedItems Table & Google Charts JSON"]

    In --> P1 --> P2 --> P3 --> P4
```

Why does the web server pass **transfer transactions** into `report.Build` even though transfers are excluded from spending? Because `report.Build` tallies them explicitly into `TransfersCount` and `TransfersPence` for the *Transfers Excluded* KPI card before `continue`-ing past them—giving the user transparent confirmation that inter-account card payments were caught and excluded from spending totals and charts.

Look at how the post-order roll-up (`rollupNode`) makes arbitrary tree depths effortless:

```mermaid
flowchart TD
    Root["Food (Direct: £0.00 | Subtree: £282.30)"]
    G["Food > Groceries (Direct: £180.50 | Subtree: £180.50)"]
    D["Food > Dining Out (Direct: £94.20 | Subtree: £94.20)"]
    C["Food > Coffee & Snacks (Direct: £7.60 | Subtree: £7.60)"]
    Root --> G
    Root --> D
    Root --> C
```

1. **Build the category tree (`BuildTree`)**: Link each category to its parent, sort siblings consistently by `(SortOrder, Name)`, compute human-readable full paths (`Food > Groceries`), and flatten into a pre-order slice (`FlatTree` and `CategoryOptions`) for indented tables and dropdowns.
2. **Accumulate direct & subtree totals**: Iterate over every non-transfer transaction. Uncategorized transactions feed the `Uncategorized` KPI; categorized (or split) transactions accumulate each allocation directly onto its target category (`DirectPence`), followed by `rollupNode`'s post-order recursive roll-up so every parent node reflects `DirectPence + sum(child.SubtreePence)`.
3. **Tabulate per-item costs & Google Charts JSON**:
   - When the user clicks a parent category (such as *Food*) in the Dashboard tree, `CollectSubtreeIDs` gathers the node plus all descendants (`Food`, `Groceries`, `Dining Out`, `Coffee & Snacks`).
   - `SelectedItems` collects every matching `ItemLine` across that entire subtree, and the **Category Breakdown Donut Chart** automatically zooms in to show the children of the selected category rather than top-level roots.
   - The **Monthly Spending vs. Credits Column Chart** groups every non-transfer transaction by `YYYY-MM` chronologically, converting integer pence to pounds (`float64(pence) / 100.0`) only at this final JSON serialization boundary.

```go internal/report/report.go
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

	<<<build google charts json>>>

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
```

### Serializing Google Charts DataTables

Google's `<google-chart>` web component accepts `data` (a 2D JSON array whose first row holds column headers) and `options` (a JSON configuration object). We serialize two charts:

1. **Spending by Category (Donut / Pie)**: At the root level, each positive top-level category (plus `Uncategorized` if positive) forms a slice colored with its configured category color. When a user drills into a parent category that has children, the chart automatically zooms in to show its direct items and child sub-categories!
2. **Monthly Spending vs. Credits (Column Chart)**: Groups every non-transfer transaction by `YYYY-MM` chronologically so spending trends are immediately legible.

```go "build google charts json"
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
```

---

[← Chapter 3: CSV Import Engine](03-CSV-Import.md) | [Contents](../README.md) | [Next: Web Server, Datastar & Brotli →](05-Web-Server-and-Datastar.md)
