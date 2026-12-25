package database

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"
)

const (
	TrashTag        = "tag"
	TrashImage      = "image"
	TrashRepository = "repository"
)

// TrashItem is something deleted that can still be brought back. For a tag or an image Content is the
// manifest; for a repository it is everything the database knew about it (repoContent).
type TrashItem struct {
	ID         int64     `json:"id"`
	Kind       string    `json:"kind"`
	Repository string    `json:"repository"`
	Tags       textList  `json:"tags"`
	Digest     string    `json:"digest"`
	Size       int64     `json:"size"`
	Content    string    `json:"-"`
	DeletedBy  string    `json:"deleted_by"`
	DeletedAt  time.Time `json:"deleted_at"`
	ExpiresAt  time.Time `json:"expires_at"`
}

const trashColumns = `id, kind, repository, tags, digest, size, content, deleted_by, deleted_at, expires_at`

func scanTrash(row interface{ Scan(...any) error }) (TrashItem, error) {
	var t TrashItem
	err := row.Scan(&t.ID, &t.Kind, &t.Repository, &t.Tags, &t.Digest, &t.Size, &t.Content, &t.DeletedBy, &t.DeletedAt, &t.ExpiresAt)
	return t, err
}

func addTrash(tx *sql.Tx, t TrashItem) (id int64, err error) {
	err = tx.QueryRow(`INSERT INTO trash (kind, repository, tags, digest, size, content, deleted_by, deleted_at, expires_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?) RETURNING id`, t.Kind, t.Repository, listText(t.Tags), t.Digest, t.Size, t.Content,
		t.DeletedBy, timeText(t.DeletedAt), timeText(t.ExpiresAt)).Scan(&id)
	return id, err
}

func (d *Database) AddTrash(t TrashItem) (id int64, err error) {
	err = d.inTx(func(tx *sql.Tx) error {
		id, err = addTrash(tx, t)
		return err
	})
	return id, err
}

func (d *Database) GetTrash(id int64) (TrashItem, error) {
	t, err := scanTrash(d.db.QueryRow(`SELECT `+trashColumns+` FROM trash WHERE id = ? AND parent_id = 0`, id))
	if errors.Is(err, sql.ErrNoRows) {
		err = ErrNotFound
	}
	return t, err
}

// ListTrash returns what can be restored, newest first. Items inside a deleted repository are left out:
// they come back with it.
func (d *Database) ListTrash() ([]TrashItem, error) {
	return collect(d, `SELECT id, kind, repository, tags, digest, size, '', deleted_by, deleted_at, expires_at
		FROM trash WHERE parent_id = 0 ORDER BY id DESC`, scanTrash)
}

// ExpiredTrash returns what is due to be deleted for good.
func (d *Database) ExpiredTrash(now time.Time) ([]TrashItem, error) {
	return collect(d, `SELECT id, kind, repository, tags, digest, size, '', deleted_by, deleted_at, expires_at
		FROM trash WHERE parent_id = 0 AND expires_at <= ? ORDER BY id`, scanTrash, timeText(now))
}

// ExpireTrash makes an item due now; id 0 means all of them.
func (d *Database) ExpireTrash(id int64, now time.Time) error {
	return d.inTx(func(tx *sql.Tx) error {
		if id == 0 {
			_, err := tx.Exec(`UPDATE trash SET expires_at = ? WHERE parent_id = 0 AND expires_at > ?`, timeText(now), timeText(now))
			return err
		}
		return one(tx.Exec(`UPDATE trash SET expires_at = min(expires_at, ?) WHERE id = ? AND parent_id = 0`, timeText(now), id))
	})
}

func (d *Database) SetTrashTags(id int64, tags []string) error {
	return d.inTx(func(tx *sql.Tx) error {
		_, err := tx.Exec(`UPDATE trash SET tags = ? WHERE id = ?`, listText(tags), id)
		return err
	})
}

// DeleteTrash forgets an item and, for a repository, the items inside it.
func (d *Database) DeleteTrash(id int64) error {
	return d.inTx(func(tx *sql.Tx) error {
		_, err := tx.Exec(`DELETE FROM trash WHERE id = ?1 OR parent_id = ?1`, id)
		return err
	})
}

// TrashedManifests returns the manifests of a repository that can still be restored: their layers have
// to stay.
func (d *Database) TrashedManifests(name string) ([][]byte, error) {
	return collect(d, `SELECT content FROM trash WHERE repository = ? AND parent_id = 0 AND kind <> 'repository'`,
		func(row interface{ Scan(...any) error }) ([]byte, error) {
			var s string
			err := row.Scan(&s)
			return []byte(s), err
		}, name)
}

type repoContent struct {
	CreatedAt time.Time     `json:"created_at"`
	Images    []ImageRecord `json:"images"`
	Released  []string      `json:"released"`
	Pulls     []Pull        `json:"pulls"`
}

func txStrings(tx *sql.Tx, query string, args ...any) ([]string, error) {
	rows, err := tx.Query(query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var s string
		if err := rows.Scan(&s); err != nil {
			return nil, err
		}
		out = append(out, s)
	}
	return out, rows.Err()
}

// readRepository collects the rows of a repository inside a transaction.
func readRepository(tx *sql.Tx, name string) (repoContent, error) {
	c := repoContent{CreatedAt: time.Now()}
	if err := tx.QueryRow(`SELECT created_at FROM repositories WHERE name = ?`, name).Scan(&c.CreatedAt); err != nil && !errors.Is(err, sql.ErrNoRows) {
		return c, err
	}
	index := map[int64]int{}
	err := func() error {
		rows, err := tx.Query(`SELECT i.id, i.tag, i.digest, i.size, i.created_at,
			COALESCE((SELECT content FROM manifests m WHERE m.image_id = i.id LIMIT 1), '') FROM images i WHERE i.name = ?`, name)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var id int64
			rec := ImageRecord{Name: name}
			if err := rows.Scan(&id, &rec.Tag, &rec.Digest, &rec.Size, &rec.CreatedAt, &rec.Content); err != nil {
				return err
			}
			index[id] = len(c.Images)
			c.Images = append(c.Images, rec)
		}
		return rows.Err()
	}()
	if err != nil {
		return c, err
	}
	err = func() error {
		rows, err := tx.Query(`SELECT image_id, digest, media_type, size FROM layers WHERE image_id IN (SELECT id FROM images WHERE name = ?) ORDER BY id`, name)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var id int64
			var l ImageLayer
			if err := rows.Scan(&id, &l.Digest, &l.MediaType, &l.Size); err != nil {
				return err
			}
			img := &c.Images[index[id]]
			img.Layers = append(img.Layers, l)
		}
		return rows.Err()
	}()
	if err != nil {
		return c, err
	}
	if c.Released, err = txStrings(tx, `SELECT digest FROM released_manifests WHERE name = ?`, name); err != nil {
		return c, err
	}
	rows, err := tx.Query(`SELECT digest, count, last_at FROM pulls WHERE name = ?`, name)
	if err != nil {
		return c, err
	}
	defer rows.Close()
	for rows.Next() {
		p, err := scanPull(rows)
		if err != nil {
			return c, err
		}
		c.Pulls = append(c.Pulls, p)
	}
	return c, rows.Err()
}

// TrashRepository moves everything the database knows about a repository into one trash item.
func (d *Database) TrashRepository(t TrashItem) (id int64, err error) {
	err = d.inTx(func(tx *sql.Tx) error {
		c, err := readRepository(tx, t.Repository)
		if err != nil {
			return err
		}
		b, err := json.Marshal(c)
		if err != nil {
			return err
		}
		t.Kind, t.Content, t.Size, t.Tags = TrashRepository, string(b), 0, nil
		for _, img := range c.Images {
			t.Size += img.Size
			t.Tags = append(t.Tags, img.Tag)
		}
		if id, err = addTrash(tx, t); err != nil {
			return err
		}
		// Its trashed tags and images go with it. An older deleted repository of the same name is an item of its own.
		if _, err := tx.Exec(`UPDATE trash SET parent_id = ? WHERE repository = ? AND parent_id = 0 AND kind <> 'repository'`, id, t.Repository); err != nil {
			return err
		}
		return deleteRepository(tx, t.Repository)
	})
	return id, err
}

// RestoreRepository brings the rows back. It fails with ErrNameTaken when the name is in use again.
func (d *Database) RestoreRepository(id int64) error {
	return d.inTx(func(tx *sql.Tx) error {
		t, err := scanTrash(tx.QueryRow(`SELECT `+trashColumns+` FROM trash WHERE id = ? AND kind = 'repository'`, id))
		if errors.Is(err, sql.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		var n int
		if err := tx.QueryRow(`SELECT (SELECT COUNT(*) FROM repositories WHERE name = ?1) + (SELECT COUNT(*) FROM images WHERE name = ?1)`, t.Repository).Scan(&n); err != nil {
			return err
		}
		if n > 0 {
			return ErrNameTaken
		}
		var c repoContent
		if err := json.Unmarshal([]byte(t.Content), &c); err != nil {
			return fmt.Errorf("trash item %d: %w", id, err)
		}
		if _, err := tx.Exec(`INSERT INTO repositories (name, created_at) VALUES (?, ?)`, t.Repository, timeText(c.CreatedAt)); err != nil {
			return err
		}
		for _, rec := range c.Images {
			if _, err := saveImageTx(tx, rec, true); err != nil {
				return err
			}
		}
		for _, digest := range c.Released {
			if _, err := tx.Exec(`INSERT OR IGNORE INTO released_manifests (name, digest) VALUES (?, ?)`, t.Repository, digest); err != nil {
				return err
			}
		}
		for _, p := range c.Pulls {
			if _, err := tx.Exec(`INSERT OR REPLACE INTO pulls (name, digest, count, last_at) VALUES (?, ?, ?, ?)`, t.Repository, p.Digest, p.Count, timeText(p.LastAt)); err != nil {
				return err
			}
		}
		if _, err := tx.Exec(`UPDATE trash SET parent_id = 0 WHERE parent_id = ?`, id); err != nil {
			return err
		}
		_, err = tx.Exec(`DELETE FROM trash WHERE id = ?`, id)
		return err
	})
}

// Snapshot writes a consistent copy of the database to a new file while it stays in use.
func (d *Database) Snapshot(path string) error {
	_, err := d.db.Exec(`VACUUM INTO ?`, path)
	return err
}

// CheckFile reports whether path is an intact Refity database.
func CheckFile(path string) error {
	db, err := sql.Open("sqlite3", "file:"+path+"?mode=ro")
	if err != nil {
		return err
	}
	defer db.Close()
	var res string
	if err := db.QueryRow(`PRAGMA quick_check`).Scan(&res); err != nil {
		return err
	}
	if res != "ok" {
		return fmt.Errorf("damaged database: %s", res)
	}
	var users int
	return db.QueryRow(`SELECT COUNT(*) FROM users`).Scan(&users)
}
