package database

import (
	"database/sql"
	"strings"
	"time"
)

// Activity is one line of the history: who did what, when and from where.
type Activity struct {
	ID         int64     `json:"id"`
	At         time.Time `json:"at"`
	Actor      string    `json:"actor"`
	ActorKind  string    `json:"actor_kind"` // user, token or system
	IP         string    `json:"ip"`
	Action     string    `json:"action"`
	Repository string    `json:"repository"`
	Target     string    `json:"target"`
	Detail     string    `json:"detail"`
}

func (d *Database) AddActivity(a Activity) error {
	return d.inTx(func(tx *sql.Tx) error {
		_, err := tx.Exec(`INSERT INTO activity (at, actor, actor_kind, ip, action, repository, target, detail) VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
			timeText(a.At), a.Actor, a.ActorKind, a.IP, a.Action, a.Repository, a.Target, a.Detail)
		return err
	})
}

// ActivityFilter selects lines of the history. Zero values do not limit.
type ActivityFilter struct {
	Before  int64    // id of the last line already seen
	Actions []string // any of these
	Search  string   // in actor, repository or target
	Limit   int
}

// ListActivity returns the newest lines first.
func (d *Database) ListActivity(f ActivityFilter) ([]Activity, error) {
	q := `SELECT id, at, actor, actor_kind, ip, action, repository, target, detail FROM activity WHERE 1 = 1`
	var args []any
	if f.Before > 0 {
		q += ` AND id < ?`
		args = append(args, f.Before)
	}
	if len(f.Actions) > 0 {
		q += ` AND action IN (?` + strings.Repeat(`, ?`, len(f.Actions)-1) + `)`
		for _, a := range f.Actions {
			args = append(args, a)
		}
	}
	if f.Search != "" {
		// instr, not LIKE: "_" is common in names and would match any character.
		q += ` AND instr(lower(actor || char(10) || repository || ':' || target), lower(?)) > 0`
		args = append(args, f.Search)
	}
	args = append(args, f.Limit)
	return collect(d, q+` ORDER BY id DESC LIMIT ?`, func(row interface{ Scan(...any) error }) (Activity, error) {
		var a Activity
		err := row.Scan(&a.ID, &a.At, &a.Actor, &a.ActorKind, &a.IP, &a.Action, &a.Repository, &a.Target, &a.Detail)
		return a, err
	}, args...)
}

// PruneActivity forgets lines older than before.
func (d *Database) PruneActivity(before time.Time) error {
	return d.inTx(func(tx *sql.Tx) error {
		_, err := tx.Exec(`DELETE FROM activity WHERE at < ?`, timeText(before))
		return err
	})
}

// Pull says how often an image was pulled and when last.
type Pull struct {
	Digest string    `json:"digest"`
	Count  int64     `json:"count"`
	LastAt time.Time `json:"last_at"`
}

func (d *Database) AddPull(name, digest string, at time.Time) error {
	return d.inTx(func(tx *sql.Tx) error {
		_, err := tx.Exec(`INSERT INTO pulls (name, digest, count, last_at) VALUES (?, ?, 1, ?)
			ON CONFLICT(name, digest) DO UPDATE SET count = count + 1, last_at = excluded.last_at`, name, digest, timeText(at))
		return err
	})
}

// GetPulls returns the pulls of a repository by digest.
func (d *Database) GetPulls(name string) (map[string]Pull, error) {
	list, err := collect(d, `SELECT digest, count, last_at FROM pulls WHERE name = ?`, scanPull, name)
	out := make(map[string]Pull, len(list))
	for _, p := range list {
		out[p.Digest] = p
	}
	return out, err
}

func scanPull(row interface{ Scan(...any) error }) (Pull, error) {
	var p Pull
	err := row.Scan(&p.Digest, &p.Count, &p.LastAt)
	return p, err
}

// DeletePulls forgets images that no longer exist.
func (d *Database) DeletePulls(name string, digests []string) error {
	if len(digests) == 0 {
		return nil
	}
	return d.inTx(func(tx *sql.Tx) error {
		for _, digest := range digests {
			if _, err := tx.Exec(`DELETE FROM pulls WHERE name = ? AND digest = ?`, name, digest); err != nil {
				return err
			}
		}
		return nil
	})
}
