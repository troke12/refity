package database

import (
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"
	"time"

	"golang.org/x/crypto/bcrypt"

	_ "github.com/mattn/go-sqlite3"
)

type Database struct {
	db *sql.DB
	// dataDir holds refity.db; the generated initial admin password is written next to it.
	dataDir string
}

// InitialAdminPasswordFile is the file, in the data directory, that receives the generated password of
// the first admin account. It is written with mode 0600 instead of being logged: container logs are
// readable by anyone with access to the Docker host or a log pipeline.
const InitialAdminPasswordFile = "initial-admin-password"

type Image struct {
	ID        int64     `json:"id"`
	Name      string    `json:"name"`
	Tag       string    `json:"tag"`
	Digest    string    `json:"digest"`
	Size      int64     `json:"size"`
	CreatedAt time.Time `json:"created_at"`
}

type Layer struct {
	ID        int64  `json:"id"`
	ImageID   int64  `json:"image_id"`
	Digest    string `json:"digest"`
	Size      int64  `json:"size"`
	MediaType string `json:"media_type"`
}

type Manifest struct {
	ID      int64  `json:"id"`
	ImageID int64  `json:"image_id"`
	Digest  string `json:"digest"`
	Content string `json:"content"`
}

type Repository struct {
	ID        int64     `json:"id"`
	Name      string    `json:"name"`
	CreatedAt time.Time `json:"created_at"`
}

type User struct {
	ID        int64     `json:"id"`
	Username  string    `json:"username"`
	PasswordHash string `json:"-"` // Don't expose password hash in JSON
	Role      string    `json:"role"`
	CreatedAt time.Time `json:"created_at"`
	// TokenVersion is bumped on password change and logout; tokens carrying an older version are rejected.
	TokenVersion int64 `json:"-"`
}

func NewDatabase(dbPath string) (*Database, error) {
	db, err := sql.Open("sqlite3", dbPath)
	if err != nil {
		return nil, err
	}

	if err := db.Ping(); err != nil {
		return nil, err
	}

	database := &Database{db: db, dataDir: filepath.Dir(dbPath)}
	if err := database.createTables(); err != nil {
		return nil, err
	}

	// Create default admin user if it doesn't exist
	if err := database.createDefaultAdmin(); err != nil {
		log.Printf("Warning: Failed to create default admin user: %v", err)
	}

	return database, nil
}

func (d *Database) createTables() error {
	// Create users table
	_, err := d.db.Exec(`
		CREATE TABLE IF NOT EXISTS users (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			username TEXT NOT NULL UNIQUE,
			password_hash TEXT NOT NULL,
			role TEXT DEFAULT 'user',
			created_at DATETIME DEFAULT CURRENT_TIMESTAMP
		)
	`)
	if err != nil {
		return err
	}

	// Create images table
	_, err = d.db.Exec(`
		CREATE TABLE IF NOT EXISTS images (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			name TEXT NOT NULL,
			tag TEXT NOT NULL,
			digest TEXT NOT NULL,
			size INTEGER NOT NULL,
			created_at DATETIME DEFAULT CURRENT_TIMESTAMP,
			UNIQUE(name, tag)
		)
	`)
	if err != nil {
		return err
	}

	if err := d.addColumnIfMissing("users", "token_version", "INTEGER NOT NULL DEFAULT 0"); err != nil {
		return fmt.Errorf("add users.token_version: %w", err)
	}

	// Migration: remove UNIQUE constraint from digest column (if old schema)
	// SQLite doesn't support ALTER TABLE DROP CONSTRAINT, so recreate the table.
	var hasUniqueDigest bool
	{
		migRows, qErr := d.db.Query(`SELECT sql FROM sqlite_master WHERE type='table' AND name='images'`)
		if qErr == nil {
			for migRows.Next() {
				var ddl string
				if migRows.Scan(&ddl) == nil {
					if strings.Contains(ddl, "digest TEXT NOT NULL UNIQUE") {
						hasUniqueDigest = true
					}
				}
			}
			migRows.Close()
		}
	}
	if hasUniqueDigest {
		log.Println("Migrating images table: removing UNIQUE constraint from digest column...")
		_, err = d.db.Exec(`
			CREATE TABLE images_new (
				id INTEGER PRIMARY KEY AUTOINCREMENT,
				name TEXT NOT NULL,
				tag TEXT NOT NULL,
				digest TEXT NOT NULL,
				size INTEGER NOT NULL,
				created_at DATETIME DEFAULT CURRENT_TIMESTAMP,
				UNIQUE(name, tag)
			);
			INSERT INTO images_new (id, name, tag, digest, size, created_at)
				SELECT id, name, tag, digest, size, created_at FROM images;
			DROP TABLE images;
			ALTER TABLE images_new RENAME TO images;
		`)
		if err != nil {
			log.Printf("Warning: migration failed: %v", err)
		} else {
			log.Println("Migration complete: images table updated")
		}
	}

	// Create repositories table
	_, err = d.db.Exec(`
		CREATE TABLE IF NOT EXISTS repositories (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			name TEXT NOT NULL UNIQUE,
			created_at DATETIME DEFAULT CURRENT_TIMESTAMP
		)
	`)
	if err != nil {
		return err
	}

	// Create layers table
	_, err = d.db.Exec(`
		CREATE TABLE IF NOT EXISTS layers (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			image_id INTEGER NOT NULL,
			digest TEXT NOT NULL,
			size INTEGER NOT NULL,
			media_type TEXT NOT NULL,
			FOREIGN KEY (image_id) REFERENCES images (id) ON DELETE CASCADE
		)
	`)
	if err != nil {
		return err
	}

	// Create manifests table
	_, err = d.db.Exec(`
		CREATE TABLE IF NOT EXISTS manifests (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			image_id INTEGER NOT NULL,
			digest TEXT NOT NULL,
			content TEXT NOT NULL,
			FOREIGN KEY (image_id) REFERENCES images (id) ON DELETE CASCADE
		)
	`)
	if err != nil {
		return err
	}

	// Create groups table
	_, err = d.db.Exec(`
		CREATE TABLE IF NOT EXISTS groups (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			name TEXT NOT NULL UNIQUE,
			created_at DATETIME DEFAULT CURRENT_TIMESTAMP
		)
	`)
	if err != nil {
		return err
	}

	return nil
}

func (d *Database) createDefaultAdmin() error {
	// Check if any user exists
	var count int
	err := d.db.QueryRow(`SELECT COUNT(*) FROM users`).Scan(&count)
	if err != nil {
		return err
	}

	if count > 0 {
		return nil // Users already exist
	}

	// Generate random password
	b := make([]byte, 12)
	if _, err := rand.Read(b); err != nil {
		return err
	}
	password := hex.EncodeToString(b)

	hashedPassword, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.DefaultCost)
	if err != nil {
		return err
	}

	// The password file is written before the account exists: if it cannot be written, no admin is
	// created and the next start tries again, instead of leaving an admin whose password nobody knows.
	passwordFile := filepath.Join(d.dataDir, InitialAdminPasswordFile)
	if err := os.WriteFile(passwordFile, []byte(password+"\n"), 0o600); err != nil {
		return fmt.Errorf("write initial admin password to %s: %w", passwordFile, err)
	}
	if err := os.Chmod(passwordFile, 0o600); err != nil { // WriteFile keeps the mode of an existing file
		return err
	}

	_, err = d.db.Exec(`
		INSERT INTO users (username, password_hash, role, created_at)
		VALUES (?, ?, 'admin', CURRENT_TIMESTAMP)
	`, "admin", string(hashedPassword))
	if err != nil {
		_ = os.Remove(passwordFile)
		return err
	}
	log.Println("==========================================================")
	log.Println("  DEFAULT ADMIN ACCOUNT CREATED (username: admin)")
	log.Printf("  Password written to %s (mode 0600)", passwordFile)
	log.Println("  Log in, change the password, then delete that file")
	log.Println("==========================================================")
	return nil
}

// addColumnIfMissing adds a column to an existing table (schema upgrades for databases created by older versions).
func (d *Database) addColumnIfMissing(table, column, definition string) error {
	rows, err := d.db.Query(`SELECT name FROM pragma_table_info(?)`, table)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			return err
		}
		if name == column {
			return nil
		}
	}
	if err := rows.Err(); err != nil {
		return err
	}
	rows.Close()
	_, err = d.db.Exec(fmt.Sprintf(`ALTER TABLE %s ADD COLUMN %s %s`, table, column, definition))
	return err
}

func (d *Database) Close() error {
	return d.db.Close()
}

// User operations
func (d *Database) GetUserByUsername(username string) (*User, error) {
	var user User
	err := d.db.QueryRow(`
		SELECT id, username, password_hash, role, created_at, token_version
		FROM users WHERE username = ?
	`, username).Scan(&user.ID, &user.Username, &user.PasswordHash, &user.Role, &user.CreatedAt, &user.TokenVersion)
	if err != nil {
		return nil, err
	}
	return &user, nil
}

func (d *Database) GetUserByID(id int64) (*User, error) {
	var user User
	err := d.db.QueryRow(`
		SELECT id, username, password_hash, role, created_at, token_version
		FROM users WHERE id = ?
	`, id).Scan(&user.ID, &user.Username, &user.PasswordHash, &user.Role, &user.CreatedAt, &user.TokenVersion)
	if err != nil {
		return nil, err
	}
	return &user, nil
}

func (d *Database) UpdateUserPassword(id int64, newPasswordHash string) error {
	// Bumping token_version revokes every token issued with the old password.
	_, err := d.db.Exec(`UPDATE users SET password_hash = ?, token_version = token_version + 1 WHERE id = ?`, newPasswordHash, id)
	return err
}

// RevokeTokens invalidates every token issued to the user so far (used by logout).
func (d *Database) RevokeTokens(id int64) error {
	_, err := d.db.Exec(`UPDATE users SET token_version = token_version + 1 WHERE id = ?`, id)
	return err
}

func (d *Database) CreateUser(username, password string, role string) (*User, error) {
	hashedPassword, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.DefaultCost)
	if err != nil {
		return nil, err
	}

	result, err := d.db.Exec(`
		INSERT INTO users (username, password_hash, role, created_at)
		VALUES (?, ?, ?, CURRENT_TIMESTAMP)
	`, username, string(hashedPassword), role)
	if err != nil {
		return nil, err
	}

	id, err := result.LastInsertId()
	if err != nil {
		return nil, err
	}

	return &User{
		ID:        id,
		Username:  username,
		Role:      role,
		CreatedAt: time.Now(),
	}, nil
}

func (d *Database) GetAllUsers() ([]*User, error) {
	rows, err := d.db.Query(`
		SELECT id, username, role, created_at
		FROM users ORDER BY created_at DESC
	`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var users []*User
	for rows.Next() {
		var user User
		err := rows.Scan(&user.ID, &user.Username, &user.Role, &user.CreatedAt)
		if err != nil {
			return nil, err
		}
		users = append(users, &user)
	}
	return users, nil
}

func (d *Database) DeleteUser(id int64) error {
	_, err := d.db.Exec(`DELETE FROM users WHERE id = ?`, id)
	return err
}

// Image operations
func (d *Database) CreateImage(name, tag, digest string, size int64) (*Image, error) {
	result, err := d.db.Exec(`
		INSERT INTO images (name, tag, digest, size, created_at)
		VALUES (?, ?, ?, ?, CURRENT_TIMESTAMP)
		ON CONFLICT(name, tag) DO UPDATE SET
			digest = excluded.digest,
			size = excluded.size,
			created_at = CURRENT_TIMESTAMP
	`, name, tag, digest, size)
	if err != nil {
		return nil, err
	}

	id, err := result.LastInsertId()
	if err != nil {
		return nil, err
	}

	return &Image{
		ID:        id,
		Name:      name,
		Tag:       tag,
		Digest:    digest,
		Size:      size,
		CreatedAt: time.Now(),
	}, nil
}

func (d *Database) GetImage(name, tag string) (*Image, error) {
	var img Image
	err := d.db.QueryRow(`
		SELECT id, name, tag, digest, size, created_at
		FROM images WHERE name = ? AND tag = ?
	`, name, tag).Scan(&img.ID, &img.Name, &img.Tag, &img.Digest, &img.Size, &img.CreatedAt)
	if err != nil {
		return nil, err
	}
	return &img, nil
}

func (d *Database) GetImageByDigest(digest string) (*Image, error) {
	var img Image
	err := d.db.QueryRow(`
		SELECT id, name, tag, digest, size, created_at
		FROM images WHERE digest = ?
	`, digest).Scan(&img.ID, &img.Name, &img.Tag, &img.Digest, &img.Size, &img.CreatedAt)
	if err != nil {
		return nil, err
	}
	return &img, nil
}

func (d *Database) GetAllImages() ([]*Image, error) {
	rows, err := d.db.Query(`
		SELECT id, name, tag, digest, size, created_at
		FROM images ORDER BY created_at DESC
	`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var images []*Image
	for rows.Next() {
		var img Image
		err := rows.Scan(&img.ID, &img.Name, &img.Tag, &img.Digest, &img.Size, &img.CreatedAt)
		if err != nil {
			return nil, err
		}
		images = append(images, &img)
	}
	return images, nil
}

func (d *Database) DeleteImage(name, tag string) error {
	_, err := d.db.Exec(`DELETE FROM images WHERE name = ? AND tag = ?`, name, tag)
	return err
}

func (d *Database) DeleteRepository(name string) error {
	// Delete from repositories table
	_, err := d.db.Exec(`DELETE FROM repositories WHERE name = ?`, name)
	if err != nil {
		return err
	}

	// Delete all images for this repository
	_, err = d.db.Exec(`DELETE FROM images WHERE name = ?`, name)
	return err
}

// Layer operations
func (d *Database) CreateLayer(imageID int64, digest, mediaType string, size int64) error {
	_, err := d.db.Exec(`
		INSERT INTO layers (image_id, digest, size, media_type)
		VALUES (?, ?, ?, ?)
	`, imageID, digest, size, mediaType)
	return err
}

func (d *Database) GetLayersByImageID(imageID int64) ([]*Layer, error) {
	rows, err := d.db.Query(`
		SELECT id, image_id, digest, size, media_type
		FROM layers WHERE image_id = ?
	`, imageID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var layers []*Layer
	for rows.Next() {
		var layer Layer
		err := rows.Scan(&layer.ID, &layer.ImageID, &layer.Digest, &layer.Size, &layer.MediaType)
		if err != nil {
			return nil, err
		}
		layers = append(layers, &layer)
	}
	return layers, nil
}

// Manifest operations
func (d *Database) CreateManifest(imageID int64, digest, content string) error {
	_, err := d.db.Exec(`
		INSERT INTO manifests (image_id, digest, content)
		VALUES (?, ?, ?)
	`, imageID, digest, content)
	return err
}

func (d *Database) GetManifestByImageID(imageID int64) (*Manifest, error) {
	var manifest Manifest
	err := d.db.QueryRow(`
		SELECT id, image_id, digest, content
		FROM manifests WHERE image_id = ?
	`, imageID).Scan(&manifest.ID, &manifest.ImageID, &manifest.Digest, &manifest.Content)
	if err != nil {
		return nil, err
	}
	return &manifest, nil
}

// Statistics
func (d *Database) GetStatistics() (int, int64, error) {
	var totalImages int
	var totalSize int64

	err := d.db.QueryRow(`SELECT COUNT(*), COALESCE(SUM(size), 0) FROM images`).Scan(&totalImages, &totalSize)
	if err != nil {
		return 0, 0, err
	}

	return totalImages, totalSize, nil
}

// Repository operations
func (d *Database) CreateRepository(name string) (*Repository, error) {
	_, err := d.db.Exec(`
		INSERT OR IGNORE INTO repositories (name, created_at)
		VALUES (?, CURRENT_TIMESTAMP)
	`, name)
	if err != nil {
		return nil, err
	}
	return d.GetRepository(name)
}

func (d *Database) GetRepository(name string) (*Repository, error) {
	var repo Repository
	err := d.db.QueryRow(`
		SELECT id, name, created_at
		FROM repositories WHERE name = ?
	`, name).Scan(&repo.ID, &repo.Name, &repo.CreatedAt)
	if err != nil {
		return nil, err
	}
	return &repo, nil
}

func (d *Database) GetAllRepositories() ([]*Repository, error) {
	rows, err := d.db.Query(`
		SELECT id, name, created_at
		FROM repositories ORDER BY created_at DESC
	`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var repositories []*Repository
	for rows.Next() {
		var repo Repository
		err := rows.Scan(&repo.ID, &repo.Name, &repo.CreatedAt)
		if err != nil {
			return nil, err
		}
		repositories = append(repositories, &repo)
	}
	return repositories, nil
}

func (d *Database) GetRepositories() ([]string, error) {
	rows, err := d.db.Query(`SELECT DISTINCT name FROM images ORDER BY name`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var repositories []string
	for rows.Next() {
		var name string
		err := rows.Scan(&name)
		if err != nil {
			return nil, err
		}
		repositories = append(repositories, name)
	}
	return repositories, nil
}

func (d *Database) GetImagesByRepository(name string) ([]*Image, error) {
	rows, err := d.db.Query(`
		SELECT id, name, tag, digest, size, created_at
		FROM images WHERE name = ? ORDER BY created_at DESC
	`, name)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var images []*Image
	for rows.Next() {
		var img Image
		err := rows.Scan(&img.ID, &img.Name, &img.Tag, &img.Digest, &img.Size, &img.CreatedAt)
		if err != nil {
			return nil, err
		}
		images = append(images, &img)
	}
	return images, nil
}

// CreateGroup creates a new group in the database
func (d *Database) CreateGroup(name string) error {
	_, err := d.db.Exec(`
		INSERT INTO groups (name, created_at)
		VALUES (?, CURRENT_TIMESTAMP)
	`, name)
	return err
}

// EnsureGroup inserts the group row if missing (idempotent). Used when a push uses group/repo before the group exists in the UI.
func (d *Database) EnsureGroup(name string) error {
	_, err := d.db.Exec(`
		INSERT OR IGNORE INTO groups (name, created_at)
		VALUES (?, CURRENT_TIMESTAMP)
	`, name)
	return err
}

// GetGroups returns all unique groups from both the groups table and repository names
func (d *Database) GetGroups() ([]string, error) {
	// Get groups from groups table
	rows, err := d.db.Query(`
		SELECT name FROM groups ORDER BY name
	`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	groupMap := make(map[string]bool)
	var groups []string
	
	// Add groups from groups table
	for rows.Next() {
		var groupName string
		err := rows.Scan(&groupName)
		if err != nil {
			return nil, err
		}
		if !groupMap[groupName] {
			groups = append(groups, groupName)
			groupMap[groupName] = true
		}
	}
	rows.Close()

	// Get groups from images table (extracted from repository names)
	rows, err = d.db.Query(`
		SELECT DISTINCT 
			CASE 
				WHEN name LIKE '%/%' THEN substr(name, 1, instr(name, '/') - 1)
				ELSE name
			END as group_name
		FROM images
		ORDER BY group_name
	`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	// Add groups from images table (avoid duplicates)
	for rows.Next() {
		var groupName string
		err := rows.Scan(&groupName)
		if err != nil {
			return nil, err
		}
		if !groupMap[groupName] {
			groups = append(groups, groupName)
			groupMap[groupName] = true
		}
	}

	return groups, nil
}

// GetRepositoriesByGroup returns all repositories that belong to a group: from images
// and from repositories table, so a repo still appears after all its tags are deleted.
func (d *Database) GetRepositoriesByGroup(groupName string) ([]string, error) {
	pattern := groupName + "/%"
	rows, err := d.db.Query(`
		SELECT DISTINCT name FROM (
			SELECT name FROM images WHERE name LIKE ?
			UNION
			SELECT name FROM repositories WHERE name LIKE ?
		) ORDER BY name
	`, pattern, pattern)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var repositories []string
	for rows.Next() {
		var repoName string
		err := rows.Scan(&repoName)
		if err != nil {
			return nil, err
		}
		repositories = append(repositories, repoName)
	}
	return repositories, nil
}

