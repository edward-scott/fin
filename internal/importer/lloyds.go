//line docs/03-CSV-Import.md:136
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
