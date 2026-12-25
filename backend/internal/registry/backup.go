package registry

import (
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"sync"
	"time"

	"refity/backend/internal/auth"
	"refity/backend/internal/database"
	"refity/backend/internal/driver/sftp"
)

// Backups of the database, once a day, next to the images on the storage. Without the database the images
// are still there, but accounts, tokens, settings, push dates and the history are gone.

const (
	// BackupDir cannot be the name of a group, so the registry API never serves anything in it.
	BackupDir        = "registry/.backup"
	backupKey        = "backup"
	backupStatusKey  = "backup_status"
	backupMaxKeep    = 90
	backupTimeout    = 15 * time.Minute
	backupRetryAfter = time.Hour
	backupHour       = 3
)

var (
	backupName = regexp.MustCompile(`^refity-\d{8}-\d{6}\.db\.gz$`)

	// ErrBackupRunning: only one backup is made at a time.
	ErrBackupRunning = errors.New("a backup is already running")

	backupRunMu      sync.Mutex // held while a backup is made
	backupSettingsMu sync.Mutex
	backupRetryAt    time.Time // after a failure; guarded by backupSettingsMu
)

type BackupSettings struct {
	Enabled bool `json:"enabled"`
	// Keep is how many backups stay on the storage.
	Keep int `json:"keep"`
	// NextRunAt also fixes the time of day of all later backups.
	NextRunAt *time.Time `json:"next_run_at"`
}

// BackupStatus is the outcome of the last backup.
type BackupStatus struct {
	At    *time.Time `json:"at"`
	Name  string     `json:"name"`
	Size  int64      `json:"size"`
	Error string     `json:"error"`
}

type BackupFile struct {
	Name      string    `json:"name"`
	Size      int64     `json:"size"`
	CreatedAt time.Time `json:"created_at"`
}

func loadBackupSettings(d *database.Database) (BackupSettings, error) {
	s := BackupSettings{Enabled: true, Keep: 7}
	v, ok, err := d.GetSetting(backupKey)
	if err != nil || !ok {
		return s, err
	}
	return s, json.Unmarshal([]byte(v), &s)
}

// loadJSONSetting reads a setting into v and reports whether there is one.
func loadJSONSetting(d *database.Database, key string, v any) (bool, error) {
	text, ok, err := d.GetSetting(key)
	if err != nil || !ok {
		return false, err
	}
	return true, json.Unmarshal([]byte(text), v)
}

func saveJSONSetting(d *database.Database, key string, v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	return d.SetSetting(key, string(b))
}

// firstBackupAt is the next night on the clock of the server.
func firstBackupAt(now time.Time) time.Time {
	t := time.Date(now.Year(), now.Month(), now.Day(), backupHour, 0, 0, 0, now.Location())
	if !t.After(now) {
		t = t.AddDate(0, 0, 1)
	}
	return t
}

func LoadBackupSettings(d *database.Database) (BackupSettings, error) {
	backupSettingsMu.Lock()
	defer backupSettingsMu.Unlock()
	return backupSettings(d, time.Now())
}

// backupSettings fills in the first run where none was set yet.
func backupSettings(d *database.Database, now time.Time) (BackupSettings, error) {
	s, err := loadBackupSettings(d)
	if err != nil || !s.Enabled || s.NextRunAt != nil {
		return s, err
	}
	first := firstBackupAt(now)
	s.NextRunAt = &first
	return s, saveJSONSetting(d, backupKey, s)
}

func SaveBackupSettings(d *database.Database, s BackupSettings) error {
	now := time.Now()
	if s.Keep < 1 || s.Keep > backupMaxKeep {
		return fmt.Errorf("keep must be between 1 and %d", backupMaxKeep)
	}
	if !s.Enabled {
		s.NextRunAt = nil
	} else if s.NextRunAt == nil || !s.NextRunAt.After(now) || s.NextRunAt.After(now.Add(48*time.Hour)) {
		return errors.New("next_run_at must be within the next two days")
	}
	backupSettingsMu.Lock()
	defer backupSettingsMu.Unlock()
	return saveJSONSetting(d, backupKey, s)
}

func LoadBackupStatus(d *database.Database) (st BackupStatus, err error) {
	v, ok, err := d.GetSetting(backupStatusKey)
	if err != nil || !ok {
		return st, err
	}
	return st, json.Unmarshal([]byte(v), &st)
}

// BackupRunning reports whether a backup is being made.
func BackupRunning() bool {
	if backupRunMu.TryLock() {
		backupRunMu.Unlock()
		return false
	}
	return true
}

// checkBackup starts a backup when one is due. A missed one is made up for right away.
func checkBackup(d *database.Database, now time.Time) error {
	backupSettingsMu.Lock()
	defer backupSettingsMu.Unlock()
	s, err := backupSettings(d, now)
	if err != nil || !s.Enabled {
		return err
	}
	due := !s.NextRunAt.After(now)
	if !due && (backupRetryAt.IsZero() || backupRetryAt.After(now)) {
		return nil
	}
	if due {
		next := following(*s.NextRunAt, now, 1)
		s.NextRunAt = &next
		if err := saveJSONSetting(d, backupKey, s); err != nil {
			return err
		}
	}
	backupRetryAt = time.Time{}
	return StartBackup(auth.ActorFrom(context.Background()), d)
}

// StartBackup makes a backup in the background.
func StartBackup(a auth.Actor, d *database.Database) error {
	if !backupRunMu.TryLock() {
		return ErrBackupRunning
	}
	if !goBackground(func(ctx context.Context) {
		defer backupRunMu.Unlock()
		runBackup(auth.WithActor(ctx, a), d)
	}) {
		backupRunMu.Unlock()
		return ErrStorage
	}
	return nil
}

func runBackup(ctx context.Context, d *database.Database) {
	ctx, cancel := context.WithTimeout(ctx, backupTimeout)
	defer cancel()
	now := time.Now()
	st := BackupStatus{At: &now}
	f, err := makeBackup(ctx, d, now)
	if err != nil {
		st.Error = err.Error()
		log.Printf("[BACKUP] failed: %v", err)
		backupSettingsMu.Lock()
		backupRetryAt = now.Add(backupRetryAfter)
		backupSettingsMu.Unlock()
	} else {
		st.Name, st.Size = f.Name, f.Size
		log.Printf("[BACKUP] %s stored (%d bytes)", f.Name, f.Size)
		Record(ctx, d, Event{Action: ActionBackup, Target: f.Name})
	}
	setProblem(ctx, d, "backup", err != nil, "The database backup failed: "+st.Error, "The database backup works again.")
	if err := saveJSONSetting(d, backupStatusKey, st); err != nil {
		log.Printf("[BACKUP] %v", err)
	}
}

func makeBackup(ctx context.Context, d *database.Database, now time.Time) (f BackupFile, err error) {
	up, ok := sftpDriver.(fileUploader)
	if !ok {
		return f, errors.New("the storage driver cannot upload files")
	}
	dir := spoolDir
	if dir == "" {
		dir = os.TempDir()
	}
	for _, left := range globAll(filepath.Join(dir, "backup-*.tmp"), filepath.Join(dir, "backup-*.tmp.gz"), filepath.Join(dir, "backup-*.tmp-journal")) {
		_ = os.Remove(left) // of a run that was cut off
	}
	raw := filepath.Join(dir, "backup-"+randToken()+".tmp")
	defer os.Remove(raw)
	defer os.Remove(raw + ".gz")
	if err := d.Snapshot(raw); err != nil {
		return f, fmt.Errorf("copying the database: %w", err)
	}
	if err := gzipFile(raw, raw+".gz"); err != nil {
		return f, fmt.Errorf("compressing: %w", err)
	}
	fi, err := os.Stat(raw + ".gz")
	if err != nil {
		return f, err
	}
	f = BackupFile{Name: now.UTC().Format("refity-20060102-150405.db.gz"), Size: fi.Size(), CreatedAt: now}
	if err := up.UploadFile(ctx, raw+".gz", BackupDir+"/"+f.Name, randToken(), false); err != nil {
		return f, fmt.Errorf("uploading: %w", err)
	}
	s, err := loadBackupSettings(d)
	if err != nil {
		return f, err
	}
	files, err := ListBackups(ctx, sftpDriver)
	if err != nil {
		return f, fmt.Errorf("listing old backups: %w", err)
	}
	for i := max(s.Keep, 1); i < len(files); i++ {
		if err := sftpDriver.Delete(ctx, BackupDir+"/"+files[i].Name); err != nil && !isNotFound(err) {
			return f, fmt.Errorf("deleting the old backup %s: %w", files[i].Name, err)
		}
	}
	return f, nil
}

func globAll(patterns ...string) (out []string) {
	for _, p := range patterns {
		m, _ := filepath.Glob(p)
		out = append(out, m...)
	}
	return out
}

func gzipFile(from, to string) error {
	in, err := os.Open(from)
	if err != nil {
		return err
	}
	defer in.Close()
	// It holds password hashes.
	out, err := os.OpenFile(to, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	z := gzip.NewWriter(out)
	_, err = io.Copy(z, in)
	return errors.Join(err, z.Close(), out.Close())
}

// ListBackups returns the backups on the storage, newest first.
func ListBackups(ctx context.Context, drv sftp.StorageDriver) ([]BackupFile, error) {
	ls, ok := drv.(infoLister)
	if !ok {
		return nil, errors.New("the storage driver cannot list file details")
	}
	fis, err := ls.ListInfo(ctx, BackupDir)
	if err != nil && !isNotFound(err) {
		return nil, err
	}
	out := []BackupFile{}
	for _, fi := range fis {
		if !backupName.MatchString(fi.Name()) {
			continue
		}
		at, err := time.Parse("refity-20060102-150405.db.gz", fi.Name())
		if err != nil {
			at = fi.ModTime()
		}
		out = append(out, BackupFile{Name: fi.Name(), Size: fi.Size(), CreatedAt: at})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name > out[j].Name })
	return out, nil
}

// OpenBackup opens a backup for reading.
func OpenBackup(ctx context.Context, drv sftp.StorageDriver, name string) (io.ReadCloser, error) {
	if !backupName.MatchString(name) {
		return nil, os.ErrNotExist
	}
	return drv.Reader(ctx, BackupDir+"/"+name, 0)
}

// StoredBackups and StoredBackup are the same with the running registry's storage.
func StoredBackups(ctx context.Context) ([]BackupFile, error) {
	if sftpDriver == nil {
		return nil, ErrStorage
	}
	return ListBackups(ctx, sftpDriver)
}

func StoredBackup(ctx context.Context, name string) (io.ReadCloser, error) {
	if sftpDriver == nil {
		return nil, ErrStorage
	}
	return OpenBackup(ctx, sftpDriver, name)
}
