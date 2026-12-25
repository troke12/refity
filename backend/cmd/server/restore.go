package main

import (
	"compress/gzip"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"

	"refity/backend/internal/config"
	"refity/backend/internal/database"
	"refity/backend/internal/driver/sftp"
	"refity/backend/internal/registry"
)

const usage = `usage:
  server                         start the registry
  server backups                 list the database backups on the storage
  server restore <name|latest>   put a backup in place of the database (stop the registry first)`

func runCommand(cfg *config.Config, args []string) error {
	if !(len(args) == 1 && args[0] == "backups") && !(len(args) == 2 && args[0] == "restore") {
		return errors.New(usage)
	}
	if cfg.FTPHost == "" || cfg.FTPUsername == "" || cfg.FTPPassword == "" {
		return errors.New("FTP config must be set in environment variables")
	}
	if cfg.FTPPort == "" {
		cfg.FTPPort = "22"
	}
	pool, err := sftp.NewDriverPool(cfg, 1)
	if err != nil {
		return err
	}
	defer pool.Close()
	drv := &sftp.PoolStorageDriver{Pool: pool}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Minute)
	defer cancel()
	files, err := registry.ListBackups(ctx, drv)
	if err != nil {
		return fmt.Errorf("listing backups: %w", err)
	}
	if args[0] == "backups" {
		for _, f := range files {
			fmt.Printf("%s  %8.1f KB\n", f.Name, float64(f.Size)/1024)
		}
		if len(files) == 0 {
			fmt.Println("no backups")
		}
		return nil
	}
	name := args[1]
	if name == "latest" {
		if len(files) == 0 {
			return errors.New("there are no backups")
		}
		name = files[0].Name
	}
	return restoreDatabase(ctx, drv, name, dataDirectory(), time.Now())
}

// restoreDatabase replaces refity.db in dir with a backup. The current database is kept under another name,
// and is only touched once the backup is complete and intact.
func restoreDatabase(ctx context.Context, drv sftp.StorageDriver, name, dir string, now time.Time) error {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	src, err := registry.OpenBackup(ctx, drv, name)
	if err != nil {
		return fmt.Errorf("opening backup %s: %w", name, err)
	}
	defer src.Close()
	tmp, err := os.CreateTemp(dir, "restore-*.tmp")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	z, err := gzip.NewReader(src)
	if err == nil {
		_, err = io.Copy(tmp, z) // verifies the checksum at the end
	}
	if err = errors.Join(err, tmp.Sync(), tmp.Close()); err != nil {
		return fmt.Errorf("reading backup %s: %w", name, err)
	}
	if err := database.CheckFile(tmp.Name()); err != nil {
		return fmt.Errorf("backup %s: %w", name, err)
	}
	target := filepath.Join(dir, "refity.db")
	if fi, err := os.Stat(target); err == nil {
		old := target + ".before-restore-" + now.UTC().Format("20060102-150405")
		if err := os.Rename(target, old); err != nil {
			return err
		}
		// A journal belongs to the old file and would be applied to the new one.
		for _, s := range []string{"-journal", "-wal", "-shm"} {
			if err := os.Rename(target+s, old+s); err != nil && !os.IsNotExist(err) {
				return err
			}
		}
		_ = os.Chmod(tmp.Name(), fi.Mode())
		fmt.Printf("the old database is kept as %s\n", old)
	} else if !os.IsNotExist(err) {
		return err
	}
	if err := os.Rename(tmp.Name(), target); err != nil {
		return err
	}
	fmt.Printf("%s restored, start the registry again\n", name)
	return nil
}
