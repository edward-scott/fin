//line docs/03-CSV-Import.md:412
package importer

import (
	"bufio"
	"context"
	"encoding/csv"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"

	"fin/internal/rules"
	"fin/internal/store"
)

// Format identifies a supported bank or card CSV dialect.
type Format string

const (
	FormatUnknown  Format = "unknown"
	FormatLloyds   Format = "lloyds"
	FormatBarclays Format = "barclays"
	FormatAmex     Format = "amex"
)

// ImportSummary reports the outcome of importing a single CSV file.
type ImportSummary struct {
	Filename        string
	Format          Format
	AccountName     string
	TotalRows       int
	Imported        int
	SkippedDupes    int
	AutoCategorized int
	AutoTransfers   int
	Warnings        []string
}

// DetectFormat inspects normalized CSV header names to identify Lloyds, Barclays, or Amex exports.
func DetectFormat(headers []string) (Format, map[string]int) {
	col := make(map[string]int, len(headers))
	for i, h := range headers {
		clean := strings.TrimPrefix(h, "\ufeff")
		clean = strings.ToLower(strings.TrimSpace(clean))
		if clean != "" {
			col[clean] = i
		}
	}

	_, hasTxDate := col["transaction date"]
	_, hasDebit := col["debit amount"]
	_, hasCredit := col["credit amount"]
	if hasTxDate && (hasDebit || hasCredit) {
		return FormatLloyds, col
	}

	_, hasDate := col["date"]
	_, hasAmount := col["amount"]
	_, hasMemo := col["memo"]
	_, hasSubcategory := col["subcategory"]
	_, hasAccount := col["account"]
	if hasDate && hasAmount && hasMemo && (hasSubcategory || hasAccount) {
		return FormatBarclays, col
	}

	_, hasMoneyOut := col["money out"]
	_, hasMoneyIn := col["money in"]
	_, hasPaidOut := col["paid out"]
	_, hasPaidIn := col["paid in"]
	if hasDate && (hasMoneyOut || hasMoneyIn || hasPaidOut || hasPaidIn) {
		return FormatBarclays, col
	}

	_, hasDesc := col["description"]
	if hasDate && hasDesc && hasAmount {
		return FormatAmex, col
	}

	return FormatUnknown, col
}

// ImportCSV parses a Lloyds Bank UK, Barclays Bank UK, or American Express UK CSV stream,
// deduplicates entries, inserts new rows into SQLite, and applies active categorization/transfer rules.
func ImportCSV(ctx context.Context, st store.Store, filename string, r io.Reader) (ImportSummary, error) {
	summary := ImportSummary{Filename: filename}

	br := bufio.NewReader(r)
	// Strip UTF-8 BOM if present.
	if bom, err := br.Peek(3); err == nil && len(bom) == 3 && bom[0] == 0xEF && bom[1] == 0xBB && bom[2] == 0xBF {
		_, _ = br.Discard(3)
	}

	cr := csv.NewReader(br)
	cr.FieldsPerRecord = -1 // tolerate trailing empty fields in exported CSVs
	cr.LazyQuotes = true

	allRecords, err := cr.ReadAll()
	if err != nil {
		return summary, fmt.Errorf("read csv %q: %w", filename, err)
	}
	if len(allRecords) < 2 {
		return summary, errors.New("csv file contains no transaction rows")
	}

	format, col := DetectFormat(allRecords[0])
	summary.Format = format

	var parsed []ParsedRow
	var warnings []string
	switch format {
	case FormatLloyds:
		parsed, warnings, err = parseLloyds(col, allRecords[1:])
	case FormatBarclays:
		parsed, warnings, err = parseBarclays(col, allRecords[1:])
	case FormatAmex:
		parsed, warnings, err = parseAmex(col, allRecords[1:])
	default:
		return summary, fmt.Errorf("unrecognized CSV headers %v (expected Lloyds Bank UK, Barclays Bank UK, or American Express UK format)", allRecords[0])
	}
	if err != nil {
		return summary, err
	}

	summary.Warnings = warnings
	summary.TotalRows = len(parsed)
	if len(parsed) == 0 {
		return summary, nil
	}

	AssignDedupHashes(parsed)

	storedRules, err := st.ListRules(ctx)
	if err != nil {
		return summary, fmt.Errorf("load rules: %w", err)
	}
	compiledRules := rules.Compile(storedRules)

	accountCache := make(map[string]store.Account)
	for _, row := range parsed {
		cacheKey := row.Institution + "|" + row.AccountRef
		acct, ok := accountCache[cacheKey]
		if !ok {
			acct, err = st.EnsureAccount(ctx, row.AccountName, row.Institution, row.AccountRef, "GBP")
			if err != nil {
				return summary, err
			}
			accountCache[cacheKey] = acct
			if summary.AccountName == "" {
				summary.AccountName = acct.Name
			}
		}

		matched := rules.Evaluate(compiledRules, row.Institution, row.Description)

		txID, inserted, err := st.InsertTransaction(ctx, store.Transaction{
			AccountID:    acct.ID,
			TxDate:       row.TxDate,
			TxType:       row.TxType,
			Description:  row.Description,
			AmountPence:  row.AmountPence,
			BalancePence: row.BalancePence,
			Reference:    row.Reference,
			DedupHash:    row.DedupHash,
			IsTransfer:   matched != nil && matched.MarkTransfer,
		})
		if err != nil {
			return summary, err
		}
		if !inserted {
			summary.SkippedDupes++
			continue
		}
		summary.Imported++

		if matched != nil {
			if matched.MarkTransfer {
				summary.AutoTransfers++
			}
			if matched.CategoryID != nil && *matched.CategoryID > 0 {
				if err := st.SetTransactionCategory(ctx, txID, *matched.CategoryID); err == nil {
					summary.AutoCategorized++
				}
			}
		}
	}

	return summary, nil
}

func cell(rec []string, col map[string]int, name string) string {
	idx, ok := col[name]
	if !ok || idx < 0 || idx >= len(rec) {
		return ""
	}
	return strings.TrimSpace(rec[idx])
}

func isBlankRecord(rec []string) bool {
	for _, f := range rec {
		if strings.TrimSpace(f) != "" {
			return false
		}
	}
	return true
}

func parseUKDate(raw string) (string, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return "", errors.New("empty date")
	}
	layouts := []string{
		"02/01/2006",
		"2/1/2006",
		"2006-01-02",
		"02-01-2006",
		"02 Jan 2006",
		"02/01/06",
	}
	for _, layout := range layouts {
		if t, err := time.Parse(layout, s); err == nil {
			return t.Format("2006-01-02"), nil
		}
	}
	return "", fmt.Errorf("unrecognized date %q", raw)
}

func abs64(v int64) int64 {
	if v < 0 {
		return -v
	}
	return v
}
