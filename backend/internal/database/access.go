package database

import (
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"time"
)

var (
	// ErrLastAdmin: without an admin nobody could manage the registry any more.
	ErrLastAdmin = errors.New("this is the last admin account")
	// ErrNotFound: no row with that id.
	ErrNotFound = errors.New("not found")
	// ErrNameTaken: another row has that name.
	ErrNameTaken = errors.New("this name is already in use")
)

// one turns "nothing changed" into ErrNotFound.
func one(res sql.Result, err error) error {
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err != nil || n > 0 {
		return err
	}
	return ErrNotFound
}

const otherAdmin = `(role <> 'admin' OR (SELECT COUNT(*) FROM users WHERE role = 'admin') > 1)`

// RemoveUser deletes an account unless it is the last admin.
func (d *Database) RemoveUser(id int64) error {
	return d.adminGuard(id, `DELETE FROM users WHERE id = ? AND `+otherAdmin, id)
}

// SetUserRole changes a role unless that would take away the last admin.
func (d *Database) SetUserRole(id int64, role string) error {
	return d.adminGuard(id, `UPDATE users SET role = ? WHERE id = ? AND (? = 'admin' OR `+otherAdmin+`)`, role, id, role)
}

func (d *Database) adminGuard(id int64, query string, args ...any) error {
	return d.inTx(func(tx *sql.Tx) error {
		err := one(tx.Exec(query, args...))
		if errors.Is(err, ErrNotFound) {
			var n int
			if err := tx.QueryRow(`SELECT COUNT(*) FROM users WHERE id = ?`, id).Scan(&n); err != nil {
				return err
			}
			if n > 0 {
				return ErrLastAdmin
			}
		}
		return err
	})
}

// AccessToken lets a machine use the registry without an account.
type AccessToken struct {
	ID      int64  `json:"id"`
	Name    string `json:"name"`
	CanPush bool   `json:"can_push"`
	// Repositories are the patterns this token is limited to; "*" is everything.
	Repositories textList   `json:"repositories"`
	CreatedBy    string     `json:"created_by"`
	CreatedAt    time.Time  `json:"created_at"`
	ExpiresAt    *time.Time `json:"expires_at"`
	LastUsedAt   *time.Time `json:"last_used_at"`
	LastUsedIP   string     `json:"last_used_ip"`
}

func hashToken(secret string) string {
	h := sha256.Sum256([]byte(secret))
	return hex.EncodeToString(h[:])
}

const tokenColumns = `id, name, can_push, repositories, created_by, created_at, expires_at, last_used_at, last_used_ip`

func scanToken(row interface{ Scan(...any) error }) (AccessToken, error) {
	var t AccessToken
	var expires, used sql.NullTime
	err := row.Scan(&t.ID, &t.Name, &t.CanPush, &t.Repositories, &t.CreatedBy, &t.CreatedAt, &expires, &used, &t.LastUsedIP)
	t.ExpiresAt, t.LastUsedAt = timePtr(expires), timePtr(used)
	return t, err
}

// CreateAccessToken stores a token under the hash of its secret.
func (d *Database) CreateAccessToken(t AccessToken, secret string) (AccessToken, error) {
	err := d.inTx(func(tx *sql.Tx) error {
		var n int
		if err := tx.QueryRow(`SELECT COUNT(*) FROM access_tokens WHERE name = ?`, t.Name).Scan(&n); err != nil {
			return err
		}
		if n > 0 {
			return ErrNameTaken
		}
		var err error
		t, err = scanToken(tx.QueryRow(`INSERT INTO access_tokens (name, hash, can_push, repositories, created_by, created_at, expires_at)
			VALUES (?, ?, ?, ?, ?, ?, ?) RETURNING `+tokenColumns,
			t.Name, hashToken(secret), t.CanPush, listText(t.Repositories), t.CreatedBy, timeText(time.Now()), timeOrNull(t.ExpiresAt)))
		return err
	})
	return t, err
}

// FindAccessToken returns the token with this secret; an expired one is returned as well.
func (d *Database) FindAccessToken(secret string) (AccessToken, error) {
	return scanToken(d.db.QueryRow(`SELECT `+tokenColumns+` FROM access_tokens WHERE hash = ?`, hashToken(secret)))
}

func (d *Database) AccessTokens() ([]AccessToken, error) {
	return collect(d, `SELECT `+tokenColumns+` FROM access_tokens ORDER BY name`, scanToken)
}

// DeleteAccessToken revokes a token and returns its name.
func (d *Database) DeleteAccessToken(id int64) (name string, err error) {
	err = d.inTx(func(tx *sql.Tx) error {
		err := tx.QueryRow(`DELETE FROM access_tokens WHERE id = ? RETURNING name`, id).Scan(&name)
		if errors.Is(err, sql.ErrNoRows) {
			return ErrNotFound
		}
		return err
	})
	return name, err
}

// TokenUsed notes when and from where a token was used.
func (d *Database) TokenUsed(id int64, ip string, at time.Time) error {
	return d.inTx(func(tx *sql.Tx) error {
		_, err := tx.Exec(`UPDATE access_tokens SET last_used_at = ?, last_used_ip = ? WHERE id = ?`, timeText(at), ip, id)
		return err
	})
}

// collect runs a query and scans every row.
func collect[T any](d *Database, query string, scan func(interface{ Scan(...any) error }) (T, error), args ...any) ([]T, error) {
	rows, err := d.db.Query(query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []T{}
	for rows.Next() {
		v, err := scan(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, rows.Err()
}
