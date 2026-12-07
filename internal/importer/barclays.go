//line docs/03-CSV-Import.md:200
package importer

import (
	"fmt"
	"strings"

	"fin/internal/store"
)

func parseBarclays(col map[string]int, records [][]string) ([]ParsedRow, []string, error) {
	var rows []ParsedRow
	var warnings []string

	_, hasSignedAmount := col["amount"]

	for lineIdx, rec := range records {
		if isBlankRecord(rec) {
			continue
		}
		lineNum := lineIdx + 2 // 1-based including header

		dateStr := cell(rec, col, "date")
		isoDate, err := parseUKDate(dateStr)
		if err != nil {
			warnings = append(warnings, fmt.Sprintf("line %d: skipped (%v)", lineNum, err))
			continue
		}

		rawDesc := cell(rec, col, "memo")
		if rawDesc == "" {
			rawDesc = cell(rec, col, "description")
		}
		desc := strings.Join(strings.Fields(rawDesc), " ")

		var amountPence int64
		if hasSignedAmount {
			amtStr := cell(rec, col, "amount")
			p, err := store.ParsePence(amtStr)
			if err != nil {
				warnings = append(warnings, fmt.Sprintf("line %d: invalid amount %q (%v)", lineNum, amtStr, err))
				continue
			}
			// Barclays reports outflows as negative and inflows as positive;
			// invert to Fin's convention (positive = spend, negative = credit/income).
			amountPence = -p
		} else {
			outStr := cell(rec, col, "money out")
			if outStr == "" {
				outStr = cell(rec, col, "paid out")
			}
			inStr := cell(rec, col, "money in")
			if inStr == "" {
				inStr = cell(rec, col, "paid in")
			}

			switch {
			case outStr != "":
				p, err := store.ParsePence(outStr)
				if err != nil {
					warnings = append(warnings, fmt.Sprintf("line %d: invalid money out %q (%v)", lineNum, outStr, err))
					continue
				}
				amountPence = abs64(p)
			case inStr != "":
				p, err := store.ParsePence(inStr)
				if err != nil {
					warnings = append(warnings, fmt.Sprintf("line %d: invalid money in %q (%v)", lineNum, inStr, err))
					continue
				}
				amountPence = -abs64(p)
			default:
				warnings = append(warnings, fmt.Sprintf("line %d: skipped row with neither money out nor money in amount", lineNum))
				continue
			}
		}

		txType := cell(rec, col, "subcategory")
		if txType == "" {
			txType = cell(rec, col, "type")
		}
		if txType == "" {
			if amountPence < 0 {
				txType = "CREDIT"
			} else {
				txType = "DEBIT"
			}
		}

		var balPtr *int64
		if balanceStr := cell(rec, col, "balance"); balanceStr != "" {
			if b, err := store.ParsePence(balanceStr); err == nil {
				balPtr = &b
			}
		}

		ref := strings.TrimPrefix(cell(rec, col, "number"), "'")

		rawAcct := strings.TrimSpace(strings.TrimPrefix(cell(rec, col, "account"), "'"))
		acctRef := "barclays-default"
		acctName := "Barclays Bank"
		if rawAcct != "" {
			parts := strings.Fields(rawAcct)
			acctRef = strings.Join(parts, "-")
			last := parts[len(parts)-1]
			suffix := last
			if len(suffix) > 4 {
				suffix = suffix[len(suffix)-4:]
			}
			acctName = fmt.Sprintf("Barclays Bank (••••%s)", suffix)
		}

		rows = append(rows, ParsedRow{
			Institution:  "barclays",
			AccountName:  acctName,
			AccountRef:   acctRef,
			TxDate:       isoDate,
			TxType:       txType,
			Description:  desc,
			AmountPence:  amountPence,
			BalancePence: balPtr,
			Reference:    ref,
		})
	}
	return rows, warnings, nil
}
