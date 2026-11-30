[← Chapter 2: Domain Model & SQLite Persistence](02-Domain-and-Database.md) | [Contents](../README.md) | [Next: Categorization Rules & Reporting →](04-Categorization-and-Reporting.md)

# Chapter 3: CSV Import Engine

Bank and credit card CSV files are notoriously inconsistent across institutions. In this chapter we build an auto-detecting CSV ingestion pipeline tailored to **Lloyds Bank UK** current accounts and **American Express UK** statements, complete with safe deduplication and automatic rule application on import.

---

## 3.1 Real-World Quirks of UK Bank & Card CSVs

1. **UTF-8 Byte Order Marks (BOM) & CRLF**: Internet banking downloads frequently start with `\xef\xbb\xbf` (to coax Microsoft Excel into UTF-8 mode) and terminate lines with `\r\n`. If not stripped, the first header cell becomes `"\ufeffTransaction Date"` and fails header matching.
2. **Lloyds Bank UK Current Account (8 columns)**:
   ```text
   Transaction Date,Transaction Type,Sort Code,Account Number,Transaction Description,Debit Amount,Credit Amount,Balance
   ```
   - Dates use UK order `DD/MM/YYYY`.
   - `Sort Code` often begins with a literal apostrophe (`'30-94-51`) so Excel preserves leading zeros.
   - `Debit Amount` and `Credit Amount` occupy separate columns; one is populated and the other is blank.
3. **American Express UK (Basic & Extended)**:
   - Basic layout: `Date,Description,Amount` (or `Date,Description,Card Member,Account #,Amount`).
   - Extended layout adds columns such as `Extended Details`, `Appears On Your Statement As`, `Address`, `Town/City`, `Postcode`, `Country`, `Reference`, and `Category`.
   - **Sign convention**: Amex reports charges as **positive** numbers (`45.20`) and statement payments or refunds as **negative** numbers (`-500.00`). Because Fin's internal convention is also *positive = spend, negative = refund/credit*, Amex amounts map directly without sign inversion.
4. **Overlapping Statements vs. Identical Same-Day Purchases**:
   - Users routinely download "last 30 days" CSVs that overlap with previous imports.
   - Yet two genuine purchases at the same coffee shop for `£3.80` on the same day have identical `(date, description, amount)`!
   - Our **occurrence-indexed hash** solves both: within an imported file, the first occurrence of a tuple hashes with `#0` and the second with `#1`. Both import cleanly on the first upload; re-uploading an overlapping statement generates the same `#0` and `#1` hashes and skips both as duplicates.

---

## 3.2 Deduplication Hashing

We compute deterministic occurrence-indexed SHA-256 hashes over normalized rows before writing them to the store.

```go internal/importer/dedup.go
package importer

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"strings"
)

// ParsedRow is an institution-neutral transaction extracted from a CSV file
// prior to deduplication and persistence.
type ParsedRow struct {
	Institution  string
	AccountName  string
	AccountRef   string
	TxDate       string // YYYY-MM-DD
	TxType       string
	Description  string
	AmountPence  int64
	BalancePence *int64
	Reference    string
	DedupHash    string
}

// AssignDedupHashes assigns deterministic occurrence-indexed SHA-256 hashes to every row.
// When an Amex statement provides an explicit unique Reference, that reference is folded
// into the fingerprint as well.
func AssignDedupHashes(rows []ParsedRow) {
	seen := make(map[string]int, len(rows))
	for i := range rows {
		r := &rows[i]
		base := fmt.Sprintf("%s|%s|%s|%s|%d|%s",
			strings.ToLower(strings.TrimSpace(r.Institution)),
			strings.TrimSpace(r.AccountRef),
			r.TxDate,
			strings.ToLower(strings.Join(strings.Fields(r.Description), " ")),
			r.AmountPence,
			strings.TrimSpace(r.Reference),
		)
		occ := seen[base]
		seen[base] = occ + 1

		sum := sha256.Sum256([]byte(fmt.Sprintf("%s|#%d", base, occ)))
		r.DedupHash = hex.EncodeToString(sum[:])
	}
}
```

---

## 3.3 Lloyds Bank UK Parser

The Lloyds parser normalizes headers case-insensitively, trims Excel-escaping apostrophes from sort codes, parses `DD/MM/YYYY` dates, and maps `Debit Amount` to positive pence and `Credit Amount` to negative pence.

```go internal/importer/lloyds.go
package importer

import (
	"fmt"
	"strings"

	"fin/internal/store"
)

func parseLloyds(col map[string]int, records [][]string) ([]ParsedRow, []string, error) {
	var rows []ParsedRow
	var warnings []string

	for lineIdx, rec := range records {
		if isBlankRecord(rec) {
			continue
		}
		lineNum := lineIdx + 2 // 1-based including header

		dateStr := cell(rec, col, "transaction date")
		isoDate, err := parseUKDate(dateStr)
		if err != nil {
			warnings = append(warnings, fmt.Sprintf("line %d: skipped (%v)", lineNum, err))
			continue
		}

		txType := cell(rec, col, "transaction type")
		sortCode := strings.TrimPrefix(cell(rec, col, "sort code"), "'")
		acctNum := strings.TrimPrefix(cell(rec, col, "account number"), "'")
		desc := cell(rec, col, "transaction description")
		debitStr := cell(rec, col, "debit amount")
		creditStr := cell(rec, col, "credit amount")
		balanceStr := cell(rec, col, "balance")

		var amountPence int64
		switch {
		case debitStr != "":
			p, err := store.ParsePence(debitStr)
			if err != nil {
				warnings = append(warnings, fmt.Sprintf("line %d: invalid debit %q (%v)", lineNum, debitStr, err))
				continue
			}
			amountPence = abs64(p)
		case creditStr != "":
			p, err := store.ParsePence(creditStr)
			if err != nil {
				warnings = append(warnings, fmt.Sprintf("line %d: invalid credit %q (%v)", lineNum, creditStr, err))
				continue
			}
			amountPence = -abs64(p)
		default:
			warnings = append(warnings, fmt.Sprintf("line %d: skipped row with neither debit nor credit amount", lineNum))
			continue
		}

		var balPtr *int64
		if balanceStr != "" {
			if b, err := store.ParsePence(balanceStr); err == nil {
				balPtr = &b
			}
		}

		acctRef := strings.Trim(fmt.Sprintf("%s-%s", sortCode, acctNum), "-")
		if acctRef == "" {
			acctRef = "lloyds-default"
		}
		acctName := "Lloyds Bank"
		if acctNum != "" {
			suffix := acctNum
			if len(suffix) > 4 {
				suffix = suffix[len(suffix)-4:]
			}
			acctName = fmt.Sprintf("Lloyds Bank (••••%s)", suffix)
		}

		rows = append(rows, ParsedRow{
			Institution:  "lloyds",
			AccountName:  acctName,
			AccountRef:   acctRef,
			TxDate:       isoDate,
			TxType:       txType,
			Description:  desc,
			AmountPence:  amountPence,
			BalancePence: balPtr,
		})
	}
	return rows, warnings, nil
}
```

---

## 3.4 American Express UK Parser

American Express UK exports vary between a compact 3-column CSV and an extended 11-column CSV containing `Reference`, `Card Member`, `Account #`, and `Extended Details`. Matching columns by normalized header name handles every variant cleanly.

```go internal/importer/amex.go
package importer

import (
	"fmt"
	"strings"

	"fin/internal/store"
)

func parseAmex(col map[string]int, records [][]string) ([]ParsedRow, []string, error) {
	var rows []ParsedRow
	var warnings []string

	for lineIdx, rec := range records {
		if isBlankRecord(rec) {
			continue
		}
		lineNum := lineIdx + 2

		dateStr := cell(rec, col, "date")
		isoDate, err := parseUKDate(dateStr)
		if err != nil {
			warnings = append(warnings, fmt.Sprintf("line %d: skipped (%v)", lineNum, err))
			continue
		}

		desc := cell(rec, col, "description")
		if desc == "" {
			desc = cell(rec, col, "appears on your statement as")
		}
		amtStr := cell(rec, col, "amount")
		amountPence, err := store.ParsePence(amtStr)
		if err != nil {
			warnings = append(warnings, fmt.Sprintf("line %d: invalid amount %q (%v)", lineNum, amtStr, err))
			continue
		}

		ref := strings.TrimPrefix(cell(rec, col, "reference"), "'")
		cardRef := strings.TrimPrefix(cell(rec, col, "account #"), "'")
		cardMember := cell(rec, col, "card member")

		acctRef := "amex-uk"
		acctName := "American Express UK"
		if cardRef != "" {
			acctRef = "amex-" + cardRef
			acctName = fmt.Sprintf("American Express (%s)", cardRef)
		} else if cardMember != "" {
			acctRef = "amex-" + strings.ToLower(strings.ReplaceAll(cardMember, " ", "-"))
			acctName = fmt.Sprintf("American Express (%s)", cardMember)
		}

		txType := "CARD"
		if amountPence < 0 {
			txType = "CREDIT"
		}

		rows = append(rows, ParsedRow{
			Institution: "amex",
			AccountName: acctName,
			AccountRef:  acctRef,
			TxDate:      isoDate,
			TxType:      txType,
			Description: desc,
			AmountPence: amountPence,
			Reference:   ref,
		})
	}
	return rows, warnings, nil
}
```

---

## 3.5 Unified Importer & Format Auto-Detection

`ImportCSV` strips any leading UTF-8 BOM, detects whether the file is from Lloyds Bank or American Express based on its header columns, deduplicates rows, persists them, and immediately runs the user's categorization & transfer rules on every newly inserted transaction.

```go internal/importer/importer.go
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
	FormatUnknown Format = "unknown"
	FormatLloyds  Format = "lloyds"
	FormatAmex    Format = "amex"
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

// DetectFormat inspects normalized CSV header names to identify Lloyds vs Amex exports.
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
	_, hasDesc := col["description"]
	_, hasAmount := col["amount"]
	if hasDate && hasDesc && hasAmount {
		return FormatAmex, col
	}

	return FormatUnknown, col
}

// ImportCSV parses a Lloyds Bank UK or American Express UK CSV stream, deduplicates entries,
// inserts new rows into SQLite, and applies active categorization/transfer rules.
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
	case FormatAmex:
		parsed, warnings, err = parseAmex(col, allRecords[1:])
	default:
		return summary, fmt.Errorf("unrecognized CSV headers %v (expected Lloyds Bank UK or American Express UK format)", allRecords[0])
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
```

---

## 3.6 Realistic UK Sample Statements (`testdata/`)

To make both automated tests and interactive exploration effortless, we tangle two realistic multi-month sample statements: one from Lloyds Bank UK and one from American Express UK. Notice the intentional real-world details:

- Lloyds sort codes prefixed with `'30-94-51`.
- Two identical `£3.80` coffee purchases at *PRET A MANGER* on the same day (`14/02/2026`) in the Amex statement to test occurrence-indexed deduplication.
- An Amex Direct Debit on Lloyds (`AMERICAN EXPRESS`, `£412.60`) and a corresponding `-412.60` `PAYMENT RECEIVED - THANK YOU` on Amex to demonstrate the **Transfer / Ignore** flag preventing double-counting.

```csv testdata/lloyds_sample.csv
Transaction Date,Transaction Type,Sort Code,Account Number,Transaction Description,Debit Amount,Credit Amount,Balance
05/01/2026,DD,'30-94-51,12345678,OCTOPUS ENERGY LTD,142.50,,2857.50
08/01/2026,DD,'30-94-51,12345678,COUNCIL TAX CAMDEN,168.00,,2689.50
12/01/2026,DEB,'30-94-51,12345678,TESCO STORES 2419,86.45,,2603.05
19/01/2026,DEB,'30-94-51,12345678,SHELL SERVICE STATION,62.30,,2540.75
25/01/2026,BGC,'30-94-51,12345678,ACME UK LTD SALARY,,3200.00,5740.75
02/02/2026,DD,'30-94-51,12345678,THAMES WATER,41.20,,5699.55
05/02/2026,DD,'30-94-51,12345678,OCTOPUS ENERGY LTD,138.90,,5560.65
10/02/2026,DD,'30-94-51,12345678,AMERICAN EXPRESS,412.60,,5148.05
15/02/2026,DEB,'30-94-51,12345678,SAINSBURYS SUPERMARKET,94.15,,5053.90
22/02/2026,DEB,'30-94-51,12345678,BP CONNECT FUEL,58.80,,4995.10
25/02/2026,BGC,'30-94-51,12345678,ACME UK LTD SALARY,,3200.00,8195.10
05/03/2026,DD,'30-94-51,12345678,OCTOPUS ENERGY LTD,124.10,,8071.00
08/03/2026,DD,'30-94-51,12345678,COUNCIL TAX CAMDEN,168.00,,7903.00
14/03/2026,DEB,'30-94-51,12345678,WAITROSE & PARTNERS,112.40,,7790.60
```

```csv testdata/amex_sample.csv
Date,Description,Card Member,Account #,Amount,Reference
06/01/2026,WAITROSE & PARTNERS LONDON,ALEX TAYLOR,-51008,64.80,'AT26010601
10/01/2026,NETFLIX.COM,ALEX TAYLOR,-51008,10.99,'AT26011001
14/01/2026,DISH00M SHOREDITCH,ALEX TAYLOR,-51008,78.50,'AT26011401
20/01/2026,BOOTS PHARMACY,ALEX TAYLOR,-51008,24.35,'AT26012001
28/01/2026,VUE CINEMAS WESTFIELD,ALEX TAYLOR,-51008,32.00,'AT26012801
10/02/2026,PAYMENT RECEIVED - THANK YOU,ALEX TAYLOR,-51008,-412.60,'AT26021001
14/02/2026,PRET A MANGER LONDON,ALEX TAYLOR,-51008,3.80,'AT26021401
14/02/2026,PRET A MANGER LONDON,ALEX TAYLOR,-51008,3.80,'AT26021402
18/02/2026,WATERSTONES PICCADILLY,ALEX TAYLOR,-51008,28.99,'AT26021801
21/02/2026,NCP CAR PARK LONDON,ALEX TAYLOR,-51008,18.50,'AT26022101
03/03/2026,NETFLIX.COM,ALEX TAYLOR,-51008,10.99,'AT26030301
09/03/2026,TESCO EXPRESS LONDON,ALEX TAYLOR,-51008,31.25,'AT26030901
16/03/2026,WAGAMAMA SOHO,ALEX TAYLOR,-51008,46.40,'AT26031601
19/03/2026,BOOTS PHARMACY REFUND,ALEX TAYLOR,-51008,-8.50,'AT26031901
```

---

[← Chapter 2: Domain Model & SQLite Persistence](02-Domain-and-Database.md) | [Contents](../README.md) | [Next: Categorization Rules & Reporting →](04-Categorization-and-Reporting.md)
