package database

import (
	"database/sql"
	"encoding/json"
	"time"
)

// tables added after the first releases; every statement can be repeated.
var newerTables = []string{
	// Secrets for machines. Only the hash is stored: the secret is random, so a fast hash is enough.
	`CREATE TABLE IF NOT EXISTS access_tokens (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		name TEXT NOT NULL UNIQUE,
		hash TEXT NOT NULL UNIQUE,
		can_push INTEGER NOT NULL,
		repositories TEXT NOT NULL,
		created_by TEXT NOT NULL,
		created_at DATETIME NOT NULL,
		expires_at DATETIME,
		last_used_at DATETIME,
		last_used_ip TEXT NOT NULL DEFAULT ''
	)`,
	`CREATE TABLE IF NOT EXISTS activity (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		at DATETIME NOT NULL,
		actor TEXT NOT NULL,
		actor_kind TEXT NOT NULL,
		ip TEXT NOT NULL,
		action TEXT NOT NULL,
		repository TEXT NOT NULL,
		target TEXT NOT NULL,
		detail TEXT NOT NULL
	)`,
	`CREATE INDEX IF NOT EXISTS activity_at ON activity (at)`,
	// Pulls are counted per image, because clients resolve a tag to a digest first and fetch that.
	`CREATE TABLE IF NOT EXISTS pulls (
		name TEXT NOT NULL,
		digest TEXT NOT NULL,
		count INTEGER NOT NULL,
		last_at DATETIME NOT NULL,
		PRIMARY KEY (name, digest)
	)`,
	`CREATE TABLE IF NOT EXISTS webhooks (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		name TEXT NOT NULL,
		url TEXT NOT NULL,
		format TEXT NOT NULL,
		secret TEXT NOT NULL,
		events TEXT NOT NULL,
		repositories TEXT NOT NULL,
		enabled INTEGER NOT NULL,
		created_at DATETIME NOT NULL,
		last_at DATETIME,
		last_error TEXT NOT NULL DEFAULT ''
	)`,
	// parent_id: this tag or image was in a repository that is in the trash itself.
	`CREATE TABLE IF NOT EXISTS trash (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		kind TEXT NOT NULL,
		repository TEXT NOT NULL,
		tags TEXT NOT NULL,
		digest TEXT NOT NULL,
		size INTEGER NOT NULL,
		content TEXT NOT NULL,
		deleted_by TEXT NOT NULL,
		deleted_at DATETIME NOT NULL,
		expires_at DATETIME NOT NULL,
		parent_id INTEGER NOT NULL DEFAULT 0
	)`,
	// Vulnerabilities by platform manifest. image is the digest the tags point at, findings a gzipped list.
	`CREATE TABLE IF NOT EXISTS scans (
		repository TEXT NOT NULL,
		digest TEXT NOT NULL,
		image TEXT NOT NULL,
		attempted_at DATETIME NOT NULL,
		scanned_at DATETIME,
		critical INTEGER NOT NULL DEFAULT 0,
		high INTEGER NOT NULL DEFAULT 0,
		medium INTEGER NOT NULL DEFAULT 0,
		low INTEGER NOT NULL DEFAULT 0,
		fixable INTEGER NOT NULL DEFAULT 0,
		system TEXT NOT NULL DEFAULT '',
		end_of_life INTEGER NOT NULL DEFAULT 0,
		findings BLOB,
		error TEXT NOT NULL DEFAULT '',
		PRIMARY KEY (repository, digest)
	)`,
	// Files the second copy still has and the main storage does not, and since when.
	`CREATE TABLE IF NOT EXISTS copy_missing (
		path TEXT PRIMARY KEY,
		since DATETIME NOT NULL
	)`,
}

func timeText(t time.Time) string { return t.UTC().Format(sqliteTimeFormat) }

// timeOrNull stores the zero time as NULL.
func timeOrNull(t *time.Time) any {
	if t == nil || t.IsZero() {
		return nil
	}
	return timeText(*t)
}

func timePtr(t sql.NullTime) *time.Time {
	if !t.Valid {
		return nil
	}
	return &t.Time
}

func listText(list []string) string {
	if list == nil {
		list = []string{}
	}
	b, _ := json.Marshal(list)
	return string(b)
}

// textList is a JSON list in a text column.
type textList []string

func (l *textList) Scan(v any) error {
	var s string
	switch v := v.(type) {
	case string:
		s = v
	case []byte:
		s = string(v)
	}
	*l = textList{}
	return json.Unmarshal([]byte(s), l)
}
