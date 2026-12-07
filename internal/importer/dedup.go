//line docs/03-CSV-Import.md:48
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
