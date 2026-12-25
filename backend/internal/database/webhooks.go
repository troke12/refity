package database

import (
	"database/sql"
	"errors"
	"time"
)

// Webhook is a URL that is called when something happens. URL and Secret are credentials.
type Webhook struct {
	ID           int64
	Name         string
	URL          string
	Format       string // json, discord or slack
	Secret       string
	Events       textList
	Repositories textList
	Enabled      bool
	CreatedAt    time.Time
	LastAt       *time.Time
	LastError    string
}

const webhookColumns = `id, name, url, format, secret, events, repositories, enabled, created_at, last_at, last_error`

func scanWebhook(row interface{ Scan(...any) error }) (Webhook, error) {
	var h Webhook
	var last sql.NullTime
	err := row.Scan(&h.ID, &h.Name, &h.URL, &h.Format, &h.Secret, &h.Events, &h.Repositories, &h.Enabled, &h.CreatedAt, &last, &h.LastError)
	h.LastAt = timePtr(last)
	return h, err
}

func (d *Database) Webhooks() ([]Webhook, error) {
	return collect(d, `SELECT `+webhookColumns+` FROM webhooks ORDER BY name, id`, scanWebhook)
}

func (d *Database) GetWebhook(id int64) (Webhook, error) {
	h, err := scanWebhook(d.db.QueryRow(`SELECT `+webhookColumns+` FROM webhooks WHERE id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		err = ErrNotFound
	}
	return h, err
}

// SaveWebhook creates a webhook (ID 0) or replaces its settings, and returns its id.
func (d *Database) SaveWebhook(h Webhook) (int64, error) {
	err := d.inTx(func(tx *sql.Tx) error {
		if h.ID == 0 {
			return tx.QueryRow(`INSERT INTO webhooks (name, url, format, secret, events, repositories, enabled, created_at)
				VALUES (?, ?, ?, ?, ?, ?, ?, ?) RETURNING id`, h.Name, h.URL, h.Format, h.Secret, listText(h.Events),
				listText(h.Repositories), h.Enabled, timeText(time.Now())).Scan(&h.ID)
		}
		return one(tx.Exec(`UPDATE webhooks SET name = ?, url = ?, format = ?, secret = ?, events = ?, repositories = ?, enabled = ? WHERE id = ?`,
			h.Name, h.URL, h.Format, h.Secret, listText(h.Events), listText(h.Repositories), h.Enabled, h.ID))
	})
	return h.ID, err
}

func (d *Database) DeleteWebhook(id int64) error {
	return d.inTx(func(tx *sql.Tx) error { return one(tx.Exec(`DELETE FROM webhooks WHERE id = ?`, id)) })
}

// WebhookSent notes the outcome of a delivery; an empty problem is a success.
func (d *Database) WebhookSent(id int64, at time.Time, problem string) error {
	return d.inTx(func(tx *sql.Tx) error {
		_, err := tx.Exec(`UPDATE webhooks SET last_at = ?, last_error = ? WHERE id = ?`, timeText(at), problem, id)
		return err
	})
}
