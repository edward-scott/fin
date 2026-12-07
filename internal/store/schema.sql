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
