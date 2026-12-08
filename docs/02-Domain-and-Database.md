[← Chapter 1: Architecture](01-Architecture.md) | [Contents](../README.md) | [Next: CSV Import Engine →](03-CSV-Import.md)

# Chapter 2: Domain Model & SQLite Persistence

A financial application lives or dies by the clarity and integrity of its data model. In this chapter we design the core domain entities, define a backend-agnostic `Store` interface so SQLite can be replaced later without disturbing upper layers, and implement the SQLite persistence layer using the pure-Go `modernc.org/sqlite` driver.

---

## 2.1 Entity-Relationship Design

```mermaid
erDiagram
    ACCOUNTS ||--o{ TRANSACTIONS : contains
    CATEGORIES ||--o{ CATEGORIES : "parent_id (tree)"
    TRANSACTIONS ||--o{ TRANSACTION_ALLOCATIONS : "split / categorized"
    CATEGORIES ||--o{ TRANSACTION_ALLOCATIONS : classifies
    CATEGORIES |o--o{ CATEGORIZATION_RULES : assigns

    ACCOUNTS {
        int id PK
        text name
        text institution
        text account_ref
        text currency
        text created_at
    }
    CATEGORIES {
        int id PK
        int parent_id FK
        text name
        text color
        int sort_order
        text created_at
    }
    TRANSACTIONS {
        int id PK
        int account_id FK
        text tx_date
        text tx_type
        text description
        int amount_pence
        int balance_pence
        text reference
        text dedup_hash UK
        int is_transfer
        text notes
        text created_at
    }
    TRANSACTION_ALLOCATIONS {
        int id PK
        int transaction_id FK
        int category_id FK
        int amount_pence
        text memo
    }
    CATEGORIZATION_RULES {
        int id PK
        text pattern
        int is_regex
        text institution
        int category_id FK
        int mark_transfer
        int priority
        text created_at
    }
```

### Why a Unified Allocation Table?

A naive schema puts a nullable `category_id` column directly on `transactions`, and later bolts on a separate `transaction_splits` table. That duality forces every reporting query, filter clause, and UI component to branch on two different tables—creating a persistent magnet for subtle double-counting or missing-row bugs.

Instead, we store **every categorization—whether 1-to-1 or split—in `transaction_allocations`**:

```mermaid
flowchart LR
    Tx["transactions row (e.g. TESCO £86.45 -> 8645 pence)"]
    Tx -->|"0 rows"| U["Uncategorized (appears in Uncategorized KPI & filter)"]
    Tx -->|"1 row"| S["Single Category (1 allocation: Groceries = 8645 pence)"]
    Tx -->|"2+ rows (SUM == 8645)"| M["Split Transaction (Groceries = 6400 + Household = 2245)"]
```

1. An **uncategorized** transaction has zero rows in `transaction_allocations` (queried cleanly via `NOT EXISTS`).
2. A **normally categorized** transaction has one row whose `amount_pence` equals `transactions.amount_pence`.
3. A **split** transaction has two or more rows whose `amount_pence` values are validated inside a SQL transaction to sum **exactly** to `transactions.amount_pence`.

This unification is also a textbook example of how explicit literate documentation protects an invariant across future edits: any developer or LLM extending Fin reads this rule right beside `schema.sql` and `SetTransactionAllocations` and immediately knows never to add a redundant `transactions.category_id` column.

---

## 2.2 Domain Models & Currency Arithmetic

We place all domain types and exact decimal-to-pence parsing/formatting helpers in `internal/store/model.go`. Notice that `ParsePence` parses decimal strings purely with integer arithmetic—never touching `float64`.

```go internal/store/model.go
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

<<<currency helpers>>>
```

### Formatting & Parsing GBP Pence

Financial displays require comma-grouped pounds with two decimal places (`£1,234.56`, `-£42.10`), while form inputs need plain signed decimals (`1234.56`, `-42.10`). `ParsePence` accepts optional currency symbols (`£`, `$`), commas, leading `+`/`-`, and zero, one, or two decimal places using pure integer math.

```go "currency helpers"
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
```

---

## 2.3 The Storage Interface

By defining all persistence operations on `store.Store`, the CSV importer, rule engine, reporting module, and HTTP server stay completely decoupled from SQLite specifics.

```go internal/store/store.go
package store

import "context"

// Store abstracts financial data persistence so SQLite can later be swapped
// for PostgreSQL or another relational database without altering application logic.
type Store interface {
	Close() error

	// SeedDefaultCategories populates an initial editable category tree if no categories exist yet.
	SeedDefaultCategories(ctx context.Context) error

	// Accounts
	EnsureAccount(ctx context.Context, name, institution, accountRef, currency string) (Account, error)
	ListAccounts(ctx context.Context) ([]Account, error)

	// Categories (tree-structured)
	CreateCategory(ctx context.Context, parentID *int64, name, color string) (Category, error)
	UpdateCategory(ctx context.Context, id int64, parentID *int64, name, color string) error
	DeleteCategory(ctx context.Context, id int64) error
	ListCategories(ctx context.Context) ([]Category, error)

	// Transactions & Allocations (1-to-1 and multi-category splits)
	InsertTransaction(ctx context.Context, tx Transaction) (id int64, inserted bool, err error)
	GetTransaction(ctx context.Context, id int64) (Transaction, error)
	CountTransactions(ctx context.Context, filter TransactionFilter) (int, error)
	ListTransactions(ctx context.Context, filter TransactionFilter) ([]Transaction, error)
	SetTransactionCategory(ctx context.Context, txID, categoryID int64) error
	SetTransactionAllocations(ctx context.Context, txID int64, allocs []Allocation) error
	SetTransactionTransfer(ctx context.Context, txID int64, isTransfer bool) error
	UpdateTransactionNotes(ctx context.Context, txID int64, notes string) error

	// Categorization Rules
	CreateRule(ctx context.Context, r Rule) (Rule, error)
	DeleteRule(ctx context.Context, id int64) error
	ListRules(ctx context.Context) ([]Rule, error)
}
```

---

## 2.4 SQLite Schema

The schema is embedded into the Go binary via `//go:embed schema.sql` and executed idempotently when the database opens. Foreign keys are enforced strictly (`ON DELETE CASCADE` for allocations when a transaction is removed; `ON DELETE RESTRICT` on categories so a category in use cannot be silently orphaned).

```sql internal/store/schema.sql
PRAGMA foreign_keys = ON;

CREATE TABLE IF NOT EXISTS accounts (
    id          INTEGER PRIMARY KEY AUTOINCREMENT,
    name        TEXT NOT NULL,
    institution TEXT NOT NULL,
    account_ref TEXT NOT NULL,
    currency    TEXT NOT NULL DEFAULT 'GBP',
    created_at  TEXT NOT NULL DEFAULT (datetime('now')),
    UNIQUE(institution, account_ref)
);

CREATE TABLE IF NOT EXISTS categories (
    id         INTEGER PRIMARY KEY AUTOINCREMENT,
    parent_id  INTEGER REFERENCES categories(id) ON DELETE RESTRICT,
    name       TEXT NOT NULL,
    color      TEXT NOT NULL DEFAULT '#0a6ed1',
    sort_order INTEGER NOT NULL DEFAULT 0,
    created_at TEXT NOT NULL DEFAULT (datetime('now'))
);

CREATE INDEX IF NOT EXISTS idx_categories_parent ON categories(parent_id);

CREATE TABLE IF NOT EXISTS transactions (
    id            INTEGER PRIMARY KEY AUTOINCREMENT,
    account_id    INTEGER NOT NULL REFERENCES accounts(id) ON DELETE RESTRICT,
    tx_date       TEXT NOT NULL,
    tx_type       TEXT NOT NULL DEFAULT '',
    description   TEXT NOT NULL,
    amount_pence  INTEGER NOT NULL,
    balance_pence INTEGER,
    reference     TEXT NOT NULL DEFAULT '',
    dedup_hash    TEXT NOT NULL UNIQUE,
    is_transfer   INTEGER NOT NULL DEFAULT 0,
    notes         TEXT NOT NULL DEFAULT '',
    created_at    TEXT NOT NULL DEFAULT (datetime('now'))
);

CREATE INDEX IF NOT EXISTS idx_transactions_date ON transactions(tx_date);
CREATE INDEX IF NOT EXISTS idx_transactions_date_id ON transactions(tx_date DESC, id DESC);
CREATE INDEX IF NOT EXISTS idx_transactions_account ON transactions(account_id);

CREATE TABLE IF NOT EXISTS transaction_allocations (
    id             INTEGER PRIMARY KEY AUTOINCREMENT,
    transaction_id INTEGER NOT NULL REFERENCES transactions(id) ON DELETE CASCADE,
    category_id    INTEGER NOT NULL REFERENCES categories(id) ON DELETE RESTRICT,
    amount_pence   INTEGER NOT NULL,
    memo           TEXT NOT NULL DEFAULT ''
);

CREATE INDEX IF NOT EXISTS idx_allocations_tx ON transaction_allocations(transaction_id);
CREATE INDEX IF NOT EXISTS idx_allocations_cat ON transaction_allocations(category_id);

CREATE TABLE IF NOT EXISTS categorization_rules (
    id            INTEGER PRIMARY KEY AUTOINCREMENT,
    pattern       TEXT NOT NULL,
    is_regex      INTEGER NOT NULL DEFAULT 0,
    institution   TEXT NOT NULL DEFAULT '',
    category_id   INTEGER REFERENCES categories(id) ON DELETE CASCADE,
    mark_transfer INTEGER NOT NULL DEFAULT 0,
    priority      INTEGER NOT NULL DEFAULT 100,
    created_at    TEXT NOT NULL DEFAULT (datetime('now'))
);
```

---

## 2.5 SQLite Implementation

We use `modernc.org/sqlite`, a pure-Go translation of SQLite requiring no C compiler at runtime or cross-compilation time. Because SQLite only permits a single concurrent writer, we set `db.SetMaxOpenConns(1)` alongside WAL mode (`journal_mode = WAL`) and a busy timeout so concurrent web requests never collide with `SQLITE_BUSY`.

```go internal/store/sqlite.go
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

<<<sqlite seed categories>>>
<<<sqlite accounts>>>
<<<sqlite categories>>>
<<<sqlite transactions>>>
<<<sqlite rules>>>
```

### Seeding a Practical Starter Category Tree

When Fin launches against a fresh database, an empty category list is intimidating. `SeedDefaultCategories` checks whether any categories already exist; if none do, it inserts a sensible starter tree (Food, Household, Car Expenses, Entertainment, Health & Personal, Income & Credits) with sub-categories and SAP-Horizon-friendly chart colors. The user is free to rename, move, extend, or delete any of them.

```go "sqlite seed categories"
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
```

### Accounts

Each imported CSV identifies an account (for instance, a Lloyds sort code + account number, or an American Express card). `EnsureAccount` upserts by `(institution, account_ref)` so repeated imports attach transactions to the same account record.

```go "sqlite accounts"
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
```

### Cycle-Safe Category Tree Management

When moving a category under a new parent (`UpdateCategory`), we must guarantee that the tree remains acyclic—a category cannot become its own parent or the child of one of its own descendants. We walk upward from the proposed `parentID` to the root before committing the update. Similarly, `DeleteCategory` checks for child categories and existing allocations so user-facing error messages are helpful rather than raw SQLite constraint failures.

```go "sqlite categories"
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
```

### Transactions, Deterministic Windowing & Transactional Split Allocations

Several careful SQL design choices keep the Transactions Ledger both fast and exact at scale:

- **Idempotent Deduplicated Inserts**: `InsertTransaction` uses `INSERT OR IGNORE` against the `UNIQUE` `dedup_hash` column and checks `RowsAffected()` to report whether a row was newly inserted (`true`) or silently skipped as a duplicate (`false`).
- **Shared Dynamic Filter Builder**: Both `CountTransactions` (needed by the virtualized table's `row-count` attribute and the navbar counter) and `ListTransactions` share `buildTransactionWhere`, ensuring total counts and visible slices can never disagree when filtering by date range, account, search string, uncategorized status, transfer visibility, or a category subtree (`EXISTS (...)`).
- **Deterministic Sort Tiebreakers (`buildTransactionOrderBy`)**: Virtualized scrolling fetches arbitrary `LIMIT` / `OFFSET` windows (for example, `OFFSET 496 LIMIT 26`). If two transactions share the same date or amount without a unique tiebreaker, SQLite is free to permute their relative order between queries—causing rows to flicker, duplicate, or vanish across scroll boundaries. Appending `t.id DESC` (or `t.id ASC` for ascending date) guarantees a strict total order.
- **Eliminating the N+1 Query Problem (`listAllocationsForTxIDs`)**: Rather than issuing one `SELECT` per transaction to load its category allocations, `ListTransactions` collects the page's transaction IDs and fetches all matching allocations in batched `IN (...)` chunks of 400 IDs (staying comfortably below SQLite's bind-parameter limit).
- **Atomic Penny-Exact Splits**: `SetTransactionAllocations` verifies that supplied allocations sum to `tx.AmountPence` down to the exact penny, then deletes and re-inserts the transaction's rows inside a single SQL transaction (`BeginTx` / `Commit`) so a failure can never leave a half-split transaction behind.

```go "sqlite transactions"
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
```

### Categorization Rules Persistence

Rules are ordered by ascending `priority` (lower number wins first), then by `id`.

```go "sqlite rules"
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
```

---

[← Chapter 1: Architecture](01-Architecture.md) | [Contents](../README.md) | [Next: CSV Import Engine →](03-CSV-Import.md)
