package sqlitex

import (
	"fmt"
	"net/url"
	"path/filepath"
	"strings"
)

// connectionPragmas apply to every connection Kingdom opens on its database.
// WAL lets readers and the one writer run side by side, and busy_timeout lets
// a writer wait for the lock instead of failing.
var connectionPragmas = []string{
	"busy_timeout(5000)",
	"foreign_keys(ON)",
	"journal_mode(WAL)",
	"synchronous(NORMAL)",
}

// DSN returns the data source name for Kingdom's database at path.
//
// Write transactions begin IMMEDIATE, taking the write lock at BEGIN, where
// SQLite waits out busy_timeout. A deferred transaction that reads and then
// writes would instead fail at once with SQLITE_BUSY when another connection
// holds or has just released the lock, because SQLite cannot wait for a lock
// on a transaction that already holds a read snapshot. Read-only transactions
// (sql.TxOptions{ReadOnly: true}) stay deferred and never wait for a writer.
func DSN(path string) (string, error) {
	trimmedPath := strings.TrimSpace(path)
	if trimmedPath == "" {
		return "", fmt.Errorf("sqlite database path is required")
	}

	var sqliteURL *url.URL
	switch {
	case strings.HasPrefix(trimmedPath, "file:"):
		parsed, err := url.Parse(trimmedPath)
		if err != nil {
			return "", fmt.Errorf("parse sqlite dsn %q: %w", trimmedPath, err)
		}
		sqliteURL = parsed
	case trimmedPath == ":memory:":
		sqliteURL = &url.URL{Scheme: "file", Opaque: ":memory:"}
	default:
		absolutePath, err := filepath.Abs(trimmedPath)
		if err != nil {
			return "", fmt.Errorf("resolve sqlite path: %w", err)
		}
		sqliteURL = &url.URL{Scheme: "file", Path: absolutePath}
	}

	query := sqliteURL.Query()
	query.Set("_txlock", "immediate")
	for _, pragma := range connectionPragmas {
		query.Add("_pragma", pragma)
	}
	sqliteURL.RawQuery = query.Encode()
	return sqliteURL.String(), nil
}
