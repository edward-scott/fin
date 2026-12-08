//line docs/02-Domain-and-Database.md:95
package store

import (
	"fmt"
	"strconv"
	"strings"
)

// Account represents a bank account or credit card from which CSV statements are imported.
type Account struct {
	ID          int64  `json:"id"`
	Name        string `json:"name"`
	Institution string `json:"institution"` // "lloyds", "barclays", or "amex"
	AccountRef  string `json:"account_ref"`
	Currency    string `json:"currency"` // "GBP"
	CreatedAt   string `json:"created_at"`
}

// Category is a node in the user-defined hierarchical expense tree.
type Category struct {
	ID        int64  `json:"id"`
	ParentID  *int64 `json:"parent_id,omitempty"`
	Name      string `json:"name"`
	Color     string `json:"color"`
	SortOrder int    `json:"sort_order"`
	CreatedAt string `json:"created_at"`
}

// Allocation assigns part (or all) of a transaction's amount to a category.
type Allocation struct {
	ID            int64  `json:"id"`
	TransactionID int64  `json:"transaction_id"`
	CategoryID    int64  `json:"category_id"`
	CategoryName  string `json:"category_name,omitempty"`
	CategoryColor string `json:"category_color,omitempty"`
	AmountPence   int64  `json:"amount_pence"`
	Memo          string `json:"memo"`
}

// Transaction is a single imported ledger entry.
// Positive AmountPence indicates spending/outflow; negative indicates refund/credit/income.
type Transaction struct {
	ID           int64        `json:"id"`
	AccountID    int64        `json:"account_id"`
	AccountName  string       `json:"account_name,omitempty"`
	Institution  string       `json:"institution,omitempty"`
	TxDate       string       `json:"tx_date"` // ISO YYYY-MM-DD
	TxType       string       `json:"tx_type"`
	Description  string       `json:"description"`
	AmountPence  int64        `json:"amount_pence"`
	BalancePence *int64       `json:"balance_pence,omitempty"`
	Reference    string       `json:"reference"`
	DedupHash    string       `json:"dedup_hash"`
	IsTransfer   bool         `json:"is_transfer"`
	Notes        string       `json:"notes"`
	Allocations  []Allocation `json:"allocations,omitempty"`
	CreatedAt    string       `json:"created_at"`
}

// IsSplit returns true when a transaction is divided across more than one category allocation.
func (t Transaction) IsSplit() bool {
	return len(t.Allocations) > 1
}

// SingleCategoryID returns the category ID when the transaction has exactly one allocation, or 0.
func (t Transaction) SingleCategoryID() int64 {
	if len(t.Allocations) == 1 {
		return t.Allocations[0].CategoryID
	}
	return 0
}

// Rule defines an automatic categorization or transfer-tagging rule matched against transaction descriptions.
type Rule struct {
	ID           int64  `json:"id"`
	Pattern      string `json:"pattern"`
	IsRegex      bool   `json:"is_regex"`
	Institution  string `json:"institution"` // "", "lloyds", "barclays", or "amex"
	CategoryID   *int64 `json:"category_id,omitempty"`
	CategoryName string `json:"category_name,omitempty"`
	MarkTransfer bool   `json:"mark_transfer"`
	Priority     int    `json:"priority"`
	CreatedAt    string `json:"created_at"`
}

// TransactionFilter constrains transaction queries for UI views and reporting.
type TransactionFilter struct {
	DateFrom          string
	DateTo            string
	AccountID         int64
	CategoryIDs       []int64
	Search            string
	UncategorizedOnly bool
	IncludeTransfers  bool
	SortBy            string // "date" (default) or "amount"
	SortDir           string // "desc" (default) or "asc"
	Limit             int
	Offset            int
}

//line docs/02-Domain-and-Database.md:203
// FormatGBP formats integer pence as a British Pound string with thousand separators.
func FormatGBP(pence int64) string {
	neg := pence < 0
	if neg {
		pence = -pence
	}
	pounds := pence / 100
	rem := pence % 100

	pStr := strconv.FormatInt(pounds, 10)
	var b strings.Builder
	if neg {
		b.WriteByte('-')
	}
	b.WriteString("£")
	for i, ch := range pStr {
		if i > 0 && (len(pStr)-i)%3 == 0 {
			b.WriteByte(',')
		}
		b.WriteRune(ch)
	}
	fmt.Fprintf(&b, ".%02d", rem)
	return b.String()
}

// FormatPoundsInput formats integer pence as a plain signed decimal string for form fields.
func FormatPoundsInput(pence int64) string {
	neg := pence < 0
	if neg {
		pence = -pence
	}
	if neg {
		return fmt.Sprintf("-%d.%02d", pence/100, pence%100)
	}
	return fmt.Sprintf("%d.%02d", pence/100, pence%100)
}

// ParsePence parses a decimal currency string (e.g. "£1,234.56", "-12.5", "40") into exact integer pence.
func ParsePence(raw string) (int64, error) {
	s := strings.TrimSpace(raw)
	s = strings.TrimPrefix(s, "'")
	s = strings.ReplaceAll(s, "£", "")
	s = strings.ReplaceAll(s, ",", "")
	s = strings.TrimSpace(s)
	if s == "" {
		return 0, fmt.Errorf("empty monetary amount")
	}

	neg := false
	if strings.HasPrefix(s, "-") {
		neg = true
		s = strings.TrimSpace(s[1:])
	} else if strings.HasPrefix(s, "+") {
		s = strings.TrimSpace(s[1:])
	}
	if s == "" {
		return 0, fmt.Errorf("invalid monetary amount %q", raw)
	}

	parts := strings.Split(s, ".")
	if len(parts) > 2 {
		return 0, fmt.Errorf("invalid monetary amount %q", raw)
	}

	wholeStr := parts[0]
	if wholeStr == "" {
		wholeStr = "0"
	}
	whole, err := strconv.ParseInt(wholeStr, 10, 64)
	if err != nil || whole < 0 {
		return 0, fmt.Errorf("invalid whole pounds in %q", raw)
	}

	var frac int64
	if len(parts) == 2 {
		fracStr := parts[1]
		switch len(fracStr) {
		case 0:
			frac = 0
		case 1:
			d, err := strconv.ParseInt(fracStr, 10, 64)
			if err != nil || d < 0 {
				return 0, fmt.Errorf("invalid pence in %q", raw)
			}
			frac = d * 10
		case 2:
			d, err := strconv.ParseInt(fracStr, 10, 64)
			if err != nil || d < 0 {
				return 0, fmt.Errorf("invalid pence in %q", raw)
			}
			frac = d
		default:
			// Round half-up if more than 2 decimal digits appear
			d, err := strconv.ParseInt(fracStr[:2], 10, 64)
			if err != nil || d < 0 {
				return 0, fmt.Errorf("invalid pence in %q", raw)
			}
			next, err := strconv.ParseInt(fracStr[2:3], 10, 64)
			if err != nil || next < 0 {
				return 0, fmt.Errorf("invalid pence in %q", raw)
			}
			if next >= 5 {
				d++
			}
			frac = d
		}
	}

	total := whole*100 + frac
	if neg {
		total = -total
	}
	return total, nil
}
