//line docs/03-CSV-Import.md:367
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
