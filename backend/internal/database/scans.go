package database

import (
	"database/sql"
	"errors"
	"time"
)

// Scan is the last result for one platform of an image.
type Scan struct {
	Repository  string
	Digest      string // of the platform
	Image       string // what the tags point at; the same as Digest for an image with one platform
	AttemptedAt time.Time
	ScannedAt   *time.Time
	Critical    int
	High        int
	Medium      int
	Low         int
	Fixable     int
	System      string
	EndOfLife   bool
	Findings    []byte
	Error       string
}

const scanColumns = `repository, digest, image, attempted_at, scanned_at, critical, high, medium, low, fixable, system, end_of_life, error`

func (d *Database) scanRows(columns, where string, args ...any) ([]Scan, error) {
	rows, err := d.db.Query(`SELECT `+columns+` FROM scans `+where, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Scan{}
	for rows.Next() {
		var s Scan
		var at sql.NullTime
		to := []any{&s.Repository, &s.Digest, &s.Image, &s.AttemptedAt, &at, &s.Critical, &s.High, &s.Medium, &s.Low, &s.Fixable, &s.System, &s.EndOfLife, &s.Error}
		if columns != scanColumns {
			to = append(to, &s.Findings)
		}
		if err := rows.Scan(to...); err != nil {
			return nil, err
		}
		s.ScannedAt = timePtr(at)
		out = append(out, s)
	}
	return out, rows.Err()
}

// Scans lists all results without their findings.
func (d *Database) Scans() ([]Scan, error) { return d.scanRows(scanColumns, "") }

// ScansWithFindings lists the results of a repository.
func (d *Database) ScansWithFindings(repository string) ([]Scan, error) {
	return d.scanRows(scanColumns+", findings", "WHERE repository = ?", repository)
}

func (d *Database) GetScan(repository, digest string) (Scan, error) {
	list, err := d.scanRows(scanColumns+", findings", "WHERE repository = ? AND digest = ?", repository, digest)
	if err == nil && len(list) == 0 {
		err = ErrNotFound
	}
	if err != nil {
		return Scan{}, err
	}
	return list[0], nil
}

func (d *Database) SaveScan(s Scan) error {
	_, err := d.db.Exec(`INSERT OR REPLACE INTO scans (`+scanColumns+`, findings) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		s.Repository, s.Digest, s.Image, timeText(s.AttemptedAt), timeOrNull(s.ScannedAt), s.Critical, s.High, s.Medium, s.Low, s.Fixable, s.System, s.EndOfLife, s.Error, s.Findings)
	return err
}

// ScanFailed notes a failed attempt and keeps what an earlier one found.
func (d *Database) ScanFailed(repository, digest, image, message string, at time.Time) error {
	old, err := d.GetScan(repository, digest)
	if err != nil && !errors.Is(err, ErrNotFound) {
		return err
	}
	old.Repository, old.Digest, old.Image, old.Error, old.AttemptedAt = repository, digest, image, message, at
	return d.SaveScan(old)
}

// PruneScans forgets results of images that no tag points at any more.
func (d *Database) PruneScans() error {
	_, err := d.db.Exec(`DELETE FROM scans WHERE NOT EXISTS (SELECT 1 FROM images WHERE images.name = scans.repository AND images.digest = scans.image)`)
	return err
}
