package pingx

import (
	"database/sql"
	"net/url"
	"path/filepath"
	"strings"
	"sync"

	_ "modernc.org/sqlite"
)

type DB struct {
	SQL *sql.DB
}

var schemaOpenMu sync.Mutex

func OpenSQLite(path string) (*DB, error) {
	schemaOpenMu.Lock()
	defer schemaOpenMu.Unlock()
	dsn := path
	if path != ":memory:" {
		clean, err := filepath.Abs(path)
		if err != nil {
			return nil, err
		}
		slash := filepath.ToSlash(clean)
		if filepath.VolumeName(clean) != "" && !strings.HasPrefix(slash, "/") {
			slash = "/" + slash
		}
		u := &url.URL{Scheme: "file", Path: slash}
		q := u.Query()
		for _, pragma := range []string{"busy_timeout(5000)", "synchronous(NORMAL)", "temp_store(MEMORY)", "foreign_keys(ON)"} {
			q.Add("_pragma", pragma)
		}
		q.Set("_txlock", "immediate")
		u.RawQuery = q.Encode()
		dsn = u.String()
	}
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, err
	}

	db.SetMaxOpenConns(4)
	if path == ":memory:" {
		db.SetMaxOpenConns(1)
	}
	if _, err := db.Exec(`PRAGMA journal_mode=WAL`); err != nil {
		db.Close()
		return nil, err
	}

	// إنشاء الجداول
	if err := InitSchema(db); err != nil {
		db.Close()
		return nil, err
	}
	return &DB{SQL: db}, nil
}
