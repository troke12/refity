package database

import (
	"database/sql"
	"time"
)

// CopyMissing returns the files the second copy has beyond the main storage, and since when.
func (d *Database) CopyMissing() (map[string]time.Time, error) {
	rows, err := d.db.Query(`SELECT path, since FROM copy_missing`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]time.Time{}
	for rows.Next() {
		var path string
		var since time.Time
		if err := rows.Scan(&path, &since); err != nil {
			return nil, err
		}
		out[path] = since
	}
	return out, rows.Err()
}

// SetCopyMissing replaces the list.
func (d *Database) SetCopyMissing(missing map[string]time.Time) error {
	return d.inTx(func(tx *sql.Tx) error {
		if _, err := tx.Exec(`DELETE FROM copy_missing`); err != nil {
			return err
		}
		for path, since := range missing {
			if _, err := tx.Exec(`INSERT INTO copy_missing (path, since) VALUES (?, ?)`, path, timeText(since)); err != nil {
				return err
			}
		}
		return nil
	})
}
