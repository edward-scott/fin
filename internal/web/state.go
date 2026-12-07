//line docs/05-Web-Server-and-Datastar.md:107
package web

import (
	"bytes"
	"encoding/json"
	"strconv"
	"strings"

	"fin/internal/importer"
	"fin/internal/report"
	"fin/internal/store"
)

// FlexInt64 unmarshals JSON numbers as well as numeric or empty JSON strings into int64.
type FlexInt64 int64

func (f *FlexInt64) UnmarshalJSON(data []byte) error {
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		*f = 0
		return nil
	}
	if trimmed[0] == '"' {
		var s string
		if err := json.Unmarshal(trimmed, &s); err != nil {
			return err
		}
		s = strings.TrimSpace(s)
		if s == "" {
			*f = 0
			return nil
		}
		v, err := strconv.ParseInt(s, 10, 64)
		if err != nil {
			*f = 0
			return nil
		}
		*f = FlexInt64(v)
		return nil
	}
	var v int64
	if err := json.Unmarshal(trimmed, &v); err != nil {
		var fl float64
		if err2 := json.Unmarshal(trimmed, &fl); err2 != nil {
			return err
		}
		*f = FlexInt64(int64(fl))
		return nil
	}
	*f = FlexInt64(v)
	return nil
}

// SplitRowSignal represents a single row inside the interactive multi-category split editor.
type SplitRowSignal struct {
	CategoryID FlexInt64 `json:"categoryId"`
	Amount     string    `json:"amount"`
	Memo       string    `json:"memo"`
}

// Signals holds the full client-side Datastar signal state sent on every request.
type Signals struct {
	Tab               string    `json:"tab"`
	DateFrom          string    `json:"dateFrom"`
	DateTo            string    `json:"dateTo"`
	AccountID         FlexInt64 `json:"accountId"`
	CategoryID        FlexInt64 `json:"categoryId"`
	Search            string    `json:"search"`
	UncategorizedOnly bool      `json:"uncategorizedOnly"`
	IncludeTransfers  bool      `json:"includeTransfers"`
	TxSortBy          string    `json:"txSortBy"`
	TxSortDir         string    `json:"txSortDir"`
	TxLimit           FlexInt64 `json:"txLimit"`

	// Category creation & editing signals
	NewCatName      string    `json:"newCatName"`
	NewCatParentID  FlexInt64 `json:"newCatParentId"`
	NewCatColor     string    `json:"newCatColor"`
	EditCatID       FlexInt64 `json:"editCatId"`
	EditCatName     string    `json:"editCatName"`
	EditCatParentID FlexInt64 `json:"editCatParentId"`
	EditCatColor    string    `json:"editCatColor"`

	// Categorization rule form signals
	RulePattern      string    `json:"rulePattern"`
	RuleIsRegex      bool      `json:"ruleIsRegex"`
	RuleInstitution  string    `json:"ruleInstitution"`
	RuleCategoryID   FlexInt64 `json:"ruleCategoryId"`
	RuleMarkTransfer bool      `json:"ruleMarkTransfer"`
	RulePriority     FlexInt64 `json:"rulePriority"`

	// Inline multi-category split editor signals
	SplitTxID FlexInt64        `json:"splitTxId"`
	SplitRows []SplitRowSignal `json:"splitRows"`
}

const txChunkSize = 50

// DefaultSignals initializes sensible defaults for a fresh page load.
func DefaultSignals() Signals {
	return Signals{
		Tab:              "dashboard",
		IncludeTransfers: true,
		TxSortBy:         "date",
		TxSortDir:        "desc",
		TxLimit:          txChunkSize,
		NewCatColor:      "#0a6ed1",
		RulePriority:     100,
	}
}

func (s *Signals) normalize() {
	switch s.Tab {
	case "dashboard", "transactions", "categories", "rules", "import":
	default:
		s.Tab = "dashboard"
	}
	switch s.TxSortBy {
	case "date", "amount":
	default:
		s.TxSortBy = "date"
	}
	switch s.TxSortDir {
	case "asc", "desc":
	default:
		s.TxSortDir = "desc"
	}
	if s.TxLimit < txChunkSize {
		s.TxLimit = txChunkSize
	}
	if s.TxLimit > 5000 {
		s.TxLimit = 5000
	}
	if strings.TrimSpace(s.NewCatColor) == "" {
		s.NewCatColor = "#0a6ed1"
	}
	if s.RulePriority <= 0 {
		s.RulePriority = 100
	}
}

// FlashMessage displays feedback banners (Positive, Negative, Information) in UI5 MessageStrip.
type FlashMessage struct {
	Design string // "Positive", "Negative", "Information", "Critical"
	Text   string
}

// PageData is the complete server-side view model rendered into templates/app.html.
type PageData struct {
	RenderSeq         int64
	Signals           Signals
	SignalsJSON       string
	Flash             *FlashMessage
	LastImport        *importer.ImportSummary
	Accounts          []store.Account
	Categories        []store.Category
	Rules             []store.Rule
	Transactions        []store.Transaction
	TxTotalCount        int
	TxHasMore           bool
	TxNextOffset        int
	DashItems           []report.ItemLine
	DashItemsTotal      int
	DashItemsHasMore    bool
	DashItemsNextOffset int
	Report              report.Summary
	SplitTransaction  *store.Transaction
	SplitRemainingGBP string
	SplitRemainingErr bool
}
