//line docs/02-Domain-and-Database.md:326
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
