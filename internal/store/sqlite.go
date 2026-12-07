//line docs/02-Domain-and-Database.md:436
package store

import (
	"context"
	"database/sql"
	_ "embed"
	"errors"
	"fmt"
	"strings"

	_ "modernc.org/sqlite"
)

//go:embed schema.sql
var schemaSQL string

// SQLiteStore implements Store backed by SQLite.
type SQLiteStore struct {
	db *sql.DB
}

// OpenSQLite opens (or creates) a SQLite database at path, applies pragmas, and runs migrations.
// Pass ":memory:" for ephemeral in-memory test databases.
func OpenSQLite(path string) (*SQLiteStore, error) {
	db, err := sql.Open("sqlite", path)
	if err != nil {
		return nil, fmt.Errorf("open sqlite %q: %w", path, err)
	}
	// SQLite handles single-writer serialization cleanly with 1 open connection.
	db.SetMaxOpenConns(1)

	if _, err := db.Exec(`PRAGMA foreign_keys = ON; PRAGMA busy_timeout = 5000;`); err != nil {
		db.Close()
		return nil, fmt.Errorf("configure pragmas: %w", err)
	}
	if path != ":memory:" {
		_, _ = db.Exec(`PRAGMA journal_mode = WAL;`)
	}
	if _, err := db.Exec(schemaSQL); err != nil {
		db.Close()
		return nil, fmt.Errorf("apply schema: %w", err)
	}
	return &SQLiteStore{db: db}, nil
}

func (s *SQLiteStore) Close() error {
	return s.db.Close()
}

//line docs/02-Domain-and-Database.md:497
func (s *SQLiteStore) SeedDefaultCategories(ctx context.Context) error {
	var count int
	if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM categories`).Scan(&count); err != nil {
		return err
	}
	if count > 0 {
		return nil
	}

	type seedGroup struct {
		name     string
		color    string
		children []string
	}
	defaults := []seedGroup{
		{name: "Food", color: "#2b7c2b", children: []string{"Groceries", "Dining Out", "Coffee & Snacks"}},
		{name: "Household", color: "#0a6ed1", children: []string{"Utilities", "Council Tax", "Supplies & Maintenance"}},
		{name: "Car Expenses", color: "#e76500", children: []string{"Fuel", "Parking & Tolls", "Insurance & Maintenance"}},
		{name: "Entertainment", color: "#8b47d7", children: []string{"Streaming & Subscriptions", "Cinema & Events", "Books & Hobbies"}},
		{name: "Shopping & Personal", color: "#c0399f", children: []string{"Clothing", "Health & Pharmacy", "Electronics"}},
		{name: "Income & Refunds", color: "#107e3e", children: []string{"Salary", "Cashback & Refunds"}},
	}

	for _, g := range defaults {
		parent, err := s.CreateCategory(ctx, nil, g.name, g.color)
		if err != nil {
			return err
		}
		for _, child := range g.children {
			if _, err := s.CreateCategory(ctx, &parent.ID, child, g.color); err != nil {
				return err
			}
		}
	}
	return nil
}
//line docs/02-Domain-and-Database.md:540
func (s *SQLiteStore) EnsureAccount(ctx context.Context, name, institution, accountRef, currency string) (Account, error) {
	if currency == "" {
		currency = "GBP"
	}
	_, err := s.db.ExecContext(ctx, `
		INSERT INTO accounts (name, institution, account_ref, currency)
		VALUES (?, ?, ?, ?)
		ON CONFLICT(institution, account_ref) DO NOTHING`,
		name, institution, accountRef, currency,
	)
	if err != nil {
		return Account{}, fmt.Errorf("ensure account: %w", err)
	}

	var a Account
	err = s.db.QueryRowContext(ctx, `
		SELECT id, name, institution, account_ref, currency, created_at
		FROM accounts
		WHERE institution = ? AND account_ref = ?`,
		institution, accountRef,
	).Scan(&a.ID, &a.Name, &a.Institution, &a.AccountRef, &a.Currency, &a.CreatedAt)
	if err != nil {
		return Account{}, fmt.Errorf("fetch account: %w", err)
	}
	return a, nil
}

func (s *SQLiteStore) ListAccounts(ctx context.Context) ([]Account, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT id, name, institution, account_ref, currency, created_at
		FROM accounts
		ORDER BY institution, name, id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []Account
	for rows.Next() {
		var a Account
		if err := rows.Scan(&a.ID, &a.Name, &a.Institution, &a.AccountRef, &a.Currency, &a.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}
//line docs/02-Domain-and-Database.md:594
func (s *SQLiteStore) CreateCategory(ctx context.Context, parentID *int64, name, color string) (Category, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return Category{}, errors.New("category name cannot be empty")
	}
	if strings.TrimSpace(color) == "" {
		color = "#0a6ed1"
	}

	var pVal sql.NullInt64
	if parentID != nil && *parentID > 0 {
		pVal = sql.NullInt64{Int64: *parentID, Valid: true}
	}

	res, err := s.db.ExecContext(ctx, `
		INSERT INTO categories (parent_id, name, color)
		VALUES (?, ?, ?)`,
		pVal, name, color,
	)
	if err != nil {
		return Category{}, fmt.Errorf("create category: %w", err)
	}
	id, err := res.LastInsertId()
	if err != nil {
		return Category{}, err
	}

	var c Category
	var outParent sql.NullInt64
	err = s.db.QueryRowContext(ctx, `
		SELECT id, parent_id, name, color, sort_order, created_at
		FROM categories WHERE id = ?`, id,
	).Scan(&c.ID, &outParent, &c.Name, &c.Color, &c.SortOrder, &c.CreatedAt)
	if err != nil {
		return Category{}, err
	}
	if outParent.Valid {
		v := outParent.Int64
		c.ParentID = &v
	}
	return c, nil
}

func (s *SQLiteStore) UpdateCategory(ctx context.Context, id int64, parentID *int64, name, color string) error {
	name = strings.TrimSpace(name)
	if name == "" {
		return errors.New("category name cannot be empty")
	}
	if strings.TrimSpace(color) == "" {
		color = "#0a6ed1"
	}

	// Cycle detection: ensure proposed parentID is neither id itself nor a descendant of id.
	if parentID != nil && *parentID > 0 {
		if *parentID == id {
			return errors.New("a category cannot be its own parent")
		}
		cats, err := s.ListCategories(ctx)
		if err != nil {
			return err
		}
		parentMap := make(map[int64]*int64, len(cats))
		for _, c := range cats {
			parentMap[c.ID] = c.ParentID
		}
		cur := parentID
		for cur != nil && *cur > 0 {
			if *cur == id {
				return errors.New("moving this category would create a cycle in the category tree")
			}
			cur = parentMap[*cur]
		}
	}

	var pVal sql.NullInt64
	if parentID != nil && *parentID > 0 {
		pVal = sql.NullInt64{Int64: *parentID, Valid: true}
	}

	res, err := s.db.ExecContext(ctx, `
		UPDATE categories
		SET parent_id = ?, name = ?, color = ?
		WHERE id = ?`,
		pVal, name, color, id,
	)
	if err != nil {
		return fmt.Errorf("update category: %w", err)
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return fmt.Errorf("category %d not found", id)
	}
	return nil
}

func (s *SQLiteStore) DeleteCategory(ctx context.Context, id int64) error {
	var childCount int
	if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM categories WHERE parent_id = ?`, id).Scan(&childCount); err != nil {
		return err
	}
	if childCount > 0 {
		return errors.New("cannot delete category while it still has sub-categories; move or delete sub-categories first")
	}

	var allocCount int
	if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM transaction_allocations WHERE category_id = ?`, id).Scan(&allocCount); err != nil {
		return err
	}
	if allocCount > 0 {
		return errors.New("cannot delete category while transactions are assigned to it; re-categorize them first")
	}

	_, err := s.db.ExecContext(ctx, `DELETE FROM categories WHERE id = ?`, id)
	return err
}

func (s *SQLiteStore) ListCategories(ctx context.Context) ([]Category, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT id, parent_id, name, color, sort_order, created_at
		FROM categories
		ORDER BY sort_order, LOWER(name), id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []Category
	for rows.Next() {
		var c Category
		var p sql.NullInt64
		if err := rows.Scan(&c.ID, &p, &c.Name, &c.Color, &c.SortOrder, &c.CreatedAt); err != nil {
			return nil, err
		}
		if p.Valid {
			v := p.Int64
			c.ParentID = &v
		}
		out = append(out, c)
	}
	return out, rows.Err()
}
//line docs/02-Domain-and-Database.md:744
func (s *SQLiteStore) InsertTransaction(ctx context.Context, tx Transaction) (int64, bool, error) {
	var bal sql.NullInt64
	if tx.BalancePence != nil {
		bal = sql.NullInt64{Int64: *tx.BalancePence, Valid: true}
	}
	isTransferInt := 0
	if tx.IsTransfer {
		isTransferInt = 1
	}

	res, err := s.db.ExecContext(ctx, `
		INSERT OR IGNORE INTO transactions
			(account_id, tx_date, tx_type, description, amount_pence, balance_pence, reference, dedup_hash, is_transfer, notes)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		tx.AccountID, tx.TxDate, tx.TxType, tx.Description, tx.AmountPence, bal, tx.Reference, tx.DedupHash, isTransferInt, tx.Notes,
	)
	if err != nil {
		return 0, false, fmt.Errorf("insert transaction: %w", err)
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return 0, false, err
	}
	if affected == 0 {
		return 0, false, nil // duplicate skipped cleanly
	}
	id, err := res.LastInsertId()
	return id, true, err
}

func (s *SQLiteStore) GetTransaction(ctx context.Context, id int64) (Transaction, error) {
	var t Transaction
	var bal sql.NullInt64
	var isTransferInt int
	err := s.db.QueryRowContext(ctx, `
		SELECT t.id, t.account_id, a.name, a.institution, t.tx_date, t.tx_type,
		       t.description, t.amount_pence, t.balance_pence, t.reference,
		       t.dedup_hash, t.is_transfer, t.notes, t.created_at
		FROM transactions t
		JOIN accounts a ON a.id = t.account_id
		WHERE t.id = ?`, id,
	).Scan(
		&t.ID, &t.AccountID, &t.AccountName, &t.Institution, &t.TxDate, &t.TxType,
		&t.Description, &t.AmountPence, &bal, &t.Reference,
		&t.DedupHash, &isTransferInt, &t.Notes, &t.CreatedAt,
	)
	if err != nil {
		return Transaction{}, err
	}
	if bal.Valid {
		v := bal.Int64
		t.BalancePence = &v
	}
	t.IsTransfer = isTransferInt != 0

	allocs, err := s.listAllocationsForTxIDs(ctx, []int64{t.ID})
	if err != nil {
		return Transaction{}, err
	}
	t.Allocations = allocs[t.ID]
	return t, nil
}

func buildTransactionWhere(f TransactionFilter) (string, []any) {
	var where []string
	var args []any

	if f.DateFrom != "" {
		where = append(where, "t.tx_date >= ?")
		args = append(args, f.DateFrom)
	}
	if f.DateTo != "" {
		where = append(where, "t.tx_date <= ?")
		args = append(args, f.DateTo)
	}
	if f.AccountID > 0 {
		where = append(where, "t.account_id = ?")
		args = append(args, f.AccountID)
	}
	if !f.IncludeTransfers {
		where = append(where, "t.is_transfer = 0")
	}
	if f.Search != "" {
		where = append(where, "(LOWER(t.description) LIKE ? OR LOWER(t.notes) LIKE ? OR LOWER(t.reference) LIKE ?)")
		pat := "%" + strings.ToLower(strings.TrimSpace(f.Search)) + "%"
		args = append(args, pat, pat, pat)
	}
	if f.UncategorizedOnly {
		where = append(where, "NOT EXISTS (SELECT 1 FROM transaction_allocations ta WHERE ta.transaction_id = t.id)")
	} else if len(f.CategoryIDs) > 0 {
		placeholders := make([]string, len(f.CategoryIDs))
		for i, cid := range f.CategoryIDs {
			placeholders[i] = "?"
			args = append(args, cid)
		}
		where = append(where, fmt.Sprintf(
			"EXISTS (SELECT 1 FROM transaction_allocations ta WHERE ta.transaction_id = t.id AND ta.category_id IN (%s))",
			strings.Join(placeholders, ","),
		))
	}

	if len(where) == 0 {
		return "", args
	}
	return " WHERE " + strings.Join(where, " AND "), args
}

func (s *SQLiteStore) CountTransactions(ctx context.Context, f TransactionFilter) (int, error) {
	whereClause, args := buildTransactionWhere(f)
	var total int
	err := s.db.QueryRowContext(ctx, "SELECT COUNT(*) FROM transactions t"+whereClause, args...).Scan(&total)
	return total, err
}

func buildTransactionOrderBy(f TransactionFilter) string {
	dir := strings.ToLower(strings.TrimSpace(f.SortDir))
	switch strings.ToLower(strings.TrimSpace(f.SortBy)) {
	case "amount":
		if dir == "asc" {
			return " ORDER BY t.amount_pence ASC, t.tx_date DESC, t.id DESC"
		}
		return " ORDER BY t.amount_pence DESC, t.tx_date DESC, t.id DESC"
	default:
		if dir == "asc" {
			return " ORDER BY t.tx_date ASC, t.id ASC"
		}
		return " ORDER BY t.tx_date DESC, t.id DESC"
	}
}

func (s *SQLiteStore) ListTransactions(ctx context.Context, f TransactionFilter) ([]Transaction, error) {
	whereClause, args := buildTransactionWhere(f)

	query := `
		SELECT t.id, t.account_id, a.name, a.institution, t.tx_date, t.tx_type,
		       t.description, t.amount_pence, t.balance_pence, t.reference,
		       t.dedup_hash, t.is_transfer, t.notes, t.created_at
		FROM transactions t
		JOIN accounts a ON a.id = t.account_id` + whereClause + buildTransactionOrderBy(f)
	if f.Limit > 0 {
		query += " LIMIT ?"
		args = append(args, f.Limit)
		if f.Offset > 0 {
			query += " OFFSET ?"
			args = append(args, f.Offset)
		}
	}

	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []Transaction
	var txIDs []int64
	for rows.Next() {
		var t Transaction
		var bal sql.NullInt64
		var isTransferInt int
		if err := rows.Scan(
			&t.ID, &t.AccountID, &t.AccountName, &t.Institution, &t.TxDate, &t.TxType,
			&t.Description, &t.AmountPence, &bal, &t.Reference,
			&t.DedupHash, &isTransferInt, &t.Notes, &t.CreatedAt,
		); err != nil {
			return nil, err
		}
		if bal.Valid {
			v := bal.Int64
			t.BalancePence = &v
		}
		t.IsTransfer = isTransferInt != 0
		out = append(out, t)
		txIDs = append(txIDs, t.ID)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}

	if len(txIDs) > 0 {
		allocMap, err := s.listAllocationsForTxIDs(ctx, txIDs)
		if err != nil {
			return nil, err
		}
		for i := range out {
			out[i].Allocations = allocMap[out[i].ID]
		}
	}
	return out, nil
}

func (s *SQLiteStore) listAllocationsForTxIDs(ctx context.Context, txIDs []int64) (map[int64][]Allocation, error) {
	result := make(map[int64][]Allocation, len(txIDs))
	// Chunk queries to stay comfortably below SQLite's parameter limit.
	const chunkSize = 400
	for start := 0; start < len(txIDs); start += chunkSize {
		end := start + chunkSize
		if end > len(txIDs) {
			end = len(txIDs)
		}
		chunk := txIDs[start:end]
		placeholders := make([]string, len(chunk))
		args := make([]any, len(chunk))
		for i, id := range chunk {
			placeholders[i] = "?"
			args[i] = id
		}
		q := fmt.Sprintf(`
			SELECT ta.id, ta.transaction_id, ta.category_id, c.name, c.color, ta.amount_pence, ta.memo
			FROM transaction_allocations ta
			JOIN categories c ON c.id = ta.category_id
			WHERE ta.transaction_id IN (%s)
			ORDER BY ta.id`, strings.Join(placeholders, ","))

		rows, err := s.db.QueryContext(ctx, q, args...)
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			var a Allocation
			if err := rows.Scan(&a.ID, &a.TransactionID, &a.CategoryID, &a.CategoryName, &a.CategoryColor, &a.AmountPence, &a.Memo); err != nil {
				rows.Close()
				return nil, err
			}
			result[a.TransactionID] = append(result[a.TransactionID], a)
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			return nil, err
		}
		rows.Close()
	}
	return result, nil
}

func (s *SQLiteStore) SetTransactionCategory(ctx context.Context, txID, categoryID int64) error {
	if categoryID == 0 {
		return s.SetTransactionAllocations(ctx, txID, nil)
	}
	tx, err := s.GetTransaction(ctx, txID)
	if err != nil {
		return err
	}
	return s.SetTransactionAllocations(ctx, txID, []Allocation{
		{CategoryID: categoryID, AmountPence: tx.AmountPence},
	})
}

func (s *SQLiteStore) SetTransactionAllocations(ctx context.Context, txID int64, allocs []Allocation) error {
	var txAmount int64
	if err := s.db.QueryRowContext(ctx, `SELECT amount_pence FROM transactions WHERE id = ?`, txID).Scan(&txAmount); err != nil {
		return fmt.Errorf("transaction %d not found: %w", txID, err)
	}

	if len(allocs) > 0 {
		var sum int64
		for _, a := range allocs {
			if a.CategoryID <= 0 {
				return errors.New("each split allocation must choose a valid category")
			}
			sum += a.AmountPence
		}
		if sum != txAmount {
			return fmt.Errorf("split allocations total %s but transaction amount is %s",
				FormatGBP(sum), FormatGBP(txAmount))
		}
	}

	sqlTx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer sqlTx.Rollback()

	if _, err := sqlTx.ExecContext(ctx, `DELETE FROM transaction_allocations WHERE transaction_id = ?`, txID); err != nil {
		return err
	}
	for _, a := range allocs {
		if _, err := sqlTx.ExecContext(ctx, `
			INSERT INTO transaction_allocations (transaction_id, category_id, amount_pence, memo)
			VALUES (?, ?, ?, ?)`,
			txID, a.CategoryID, a.AmountPence, strings.TrimSpace(a.Memo),
		); err != nil {
			return fmt.Errorf("insert allocation: %w", err)
		}
	}
	return sqlTx.Commit()
}

func (s *SQLiteStore) SetTransactionTransfer(ctx context.Context, txID int64, isTransfer bool) error {
	val := 0
	if isTransfer {
		val = 1
	}
	_, err := s.db.ExecContext(ctx, `UPDATE transactions SET is_transfer = ? WHERE id = ?`, val, txID)
	return err
}

func (s *SQLiteStore) UpdateTransactionNotes(ctx context.Context, txID int64, notes string) error {
	_, err := s.db.ExecContext(ctx, `UPDATE transactions SET notes = ? WHERE id = ?`, strings.TrimSpace(notes), txID)
	return err
}
//line docs/02-Domain-and-Database.md:1053
func (s *SQLiteStore) CreateRule(ctx context.Context, r Rule) (Rule, error) {
	r.Pattern = strings.TrimSpace(r.Pattern)
	if r.Pattern == "" {
		return Rule{}, errors.New("rule pattern cannot be empty")
	}
	if !r.MarkTransfer && (r.CategoryID == nil || *r.CategoryID <= 0) {
		return Rule{}, errors.New("rule must assign a category or mark as transfer")
	}
	if r.Priority <= 0 {
		r.Priority = 100
	}

	isRegexInt := 0
	if r.IsRegex {
		isRegexInt = 1
	}
	markTransferInt := 0
	if r.MarkTransfer {
		markTransferInt = 1
	}
	var catVal sql.NullInt64
	if r.CategoryID != nil && *r.CategoryID > 0 {
		catVal = sql.NullInt64{Int64: *r.CategoryID, Valid: true}
	}

	res, err := s.db.ExecContext(ctx, `
		INSERT INTO categorization_rules (pattern, is_regex, institution, category_id, mark_transfer, priority)
		VALUES (?, ?, ?, ?, ?, ?)`,
		r.Pattern, isRegexInt, strings.ToLower(strings.TrimSpace(r.Institution)), catVal, markTransferInt, r.Priority,
	)
	if err != nil {
		return Rule{}, fmt.Errorf("create rule: %w", err)
	}
	id, err := res.LastInsertId()
	if err != nil {
		return Rule{}, err
	}
	r.ID = id
	return r, nil
}

func (s *SQLiteStore) DeleteRule(ctx context.Context, id int64) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM categorization_rules WHERE id = ?`, id)
	return err
}

func (s *SQLiteStore) ListRules(ctx context.Context) ([]Rule, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT r.id, r.pattern, r.is_regex, r.institution, r.category_id,
		       COALESCE(c.name, ''), r.mark_transfer, r.priority, r.created_at
		FROM categorization_rules r
		LEFT JOIN categories c ON c.id = r.category_id
		ORDER BY r.priority ASC, r.id ASC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []Rule
	for rows.Next() {
		var r Rule
		var isRegexInt, markTransferInt int
		var catID sql.NullInt64
		if err := rows.Scan(
			&r.ID, &r.Pattern, &isRegexInt, &r.Institution, &catID,
			&r.CategoryName, &markTransferInt, &r.Priority, &r.CreatedAt,
		); err != nil {
			return nil, err
		}
		r.IsRegex = isRegexInt != 0
		r.MarkTransfer = markTransferInt != 0
		if catID.Valid {
			v := catID.Int64
			r.CategoryID = &v
		}
		out = append(out, r)
	}
	return out, rows.Err()
}
