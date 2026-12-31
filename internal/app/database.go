package app

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"syscall"

	"github.com/sandrolain/entitybase/internal/config"
	"github.com/sandrolain/entitybase/internal/secrets"
	"github.com/sandrolain/entitybase/internal/store/sqlite"
)

func databasePath(dir string) string {
	return filepath.Join(dir, "entitybase.db")
}

func databaseBackupPath(dir string) string {
	return databasePath(dir) + ".bak"
}

func lockDataDir(dir string) (*os.File, error) {
	if err := os.MkdirAll(dir, 0700); err != nil {
		return nil, err
	}
	// Lock the directory inode itself: unlinking a lock file must not let a
	// second process lock a different inode for the same data directory.
	lock, err := os.Open(dir)
	if err != nil {
		return nil, fmt.Errorf("open data directory lock: %w", err)
	}
	for {
		err = syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
		if !errors.Is(err, syscall.EINTR) {
			break
		}
	}
	if err != nil {
		if errors.Is(err, syscall.EWOULDBLOCK) {
			err = fmt.Errorf("data directory %q is locked by another entitybase process", dir)
		} else {
			err = fmt.Errorf("lock data directory %q: %w", dir, err)
		}
		return nil, errors.Join(err, lock.Close())
	}
	return lock, nil
}

func Backup(ctx context.Context, c config.Config, file string) error {
	return sqlite.BackupWithFiles(ctx, databasePath(c.DataDir), file, filepath.Join(c.DataDir, "files"), c.BusyTimeout)
}

func Restore(ctx context.Context, c config.Config, file string) (err error) {
	var keys *secrets.Keyring
	if c.Secrets.KeyFile != "" {
		keys, err = secrets.Load(c.Secrets.KeyFile)
		if err != nil {
			return fmt.Errorf("secrets.key_file: %w", err)
		}
	}
	lock, err := lockDataDir(c.DataDir)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, lock.Close()) }()
	if err = sqlite.Restore(ctx, file, databasePath(c.DataDir), c.BusyTimeout); err != nil {
		return err
	}
	recipients, checkErr := sqlite.ReadSecretRecipients(ctx, databasePath(c.DataDir))
	if checkErr != nil {
		slog.WarnContext(ctx, "check restored secret key recipients", "error", checkErr)
		return nil
	}
	if missing := missingRecipients(recipients, keys); len(missing) > 0 {
		warnMissingSecretRecipients(ctx, missing)
	}
	return nil
}
