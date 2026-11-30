//line docs/04-Categorization-and-Reporting.md:17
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
