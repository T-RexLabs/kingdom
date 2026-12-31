package sqlitex

import (
	"database/sql"

	_ "modernc.org/sqlite"
)

// ServicePool is the number of connections a Kingdom service keeps open on
// its database.
const ServicePool = 4

// Open opens Kingdom's database at path with the settings of DSN and a pool of
// conns connections. Every Kingdom process opens its database here.
func Open(path string, conns int) (*sql.DB, error) {
	dsn, err := DSN(path)
	if err != nil {
		return nil, err
	}
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(conns)
	db.SetMaxIdleConns(conns)
	return db, nil
}
