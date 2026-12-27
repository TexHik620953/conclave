package store

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// BackupSummary describes a verified consistent SQLite snapshot.
type BackupSummary struct {
	Path     string `json:"path"`
	Source   string `json:"source"`
	Sessions int64  `json:"sessions"`
	Runs     int64  `json:"runs"`
	Events   int64  `json:"events"`
	Tasks    int64  `json:"tasks"`
}

func sameDatabasePath(a, b string) bool {
	aa, errA := filepath.Abs(a)
	bb, errB := filepath.Abs(b)
	if errA == nil && errB == nil {
		if strings.EqualFold(filepath.Clean(aa), filepath.Clean(bb)) {
			return true
		}
		if sa, err := os.Stat(aa); err == nil {
			if sb, err := os.Stat(bb); err == nil {
				return os.SameFile(sa, sb)
			}
		}
	}
	return false
}

func sqliteQuote(path string) string {
	return "'" + strings.ReplaceAll(filepath.ToSlash(path), "'", "''") + "'"
}

// BackupDatabase creates a consistent SQLite snapshot including committed WAL
// contents via VACUUM INTO, verifies its integrity, counts core tables and
// atomically moves it into place. It never opens/migrates the source schema.
func BackupDatabase(ctx context.Context, srcPath, destPath string) (BackupSummary, error) {
	if strings.TrimSpace(srcPath) == "" || strings.TrimSpace(destPath) == "" {
		return BackupSummary{}, fmt.Errorf("source and destination database paths are required")
	}
	src, err := filepath.Abs(srcPath)
	if err != nil {
		return BackupSummary{}, err
	}
	dest, err := filepath.Abs(destPath)
	if err != nil {
		return BackupSummary{}, err
	}
	if st, err := os.Stat(src); err != nil || st.IsDir() {
		return BackupSummary{}, fmt.Errorf("source database not found: %s", src)
	}
	if sameDatabasePath(src, dest) {
		return BackupSummary{}, fmt.Errorf("backup destination must differ from the source database")
	}
	if _, err := os.Stat(dest); err == nil {
		return BackupSummary{}, fmt.Errorf("backup destination already exists: %s", dest)
	} else if !os.IsNotExist(err) {
		return BackupSummary{}, err
	}
	dir := filepath.Dir(dest)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return BackupSummary{}, err
	}
	tmp := filepath.Join(dir, fmt.Sprintf(".%s.tmp-%d", filepath.Base(dest), time.Now().UnixNano()))
	defer os.Remove(tmp)

	sourceDB, err := sql.Open("sqlite", src+"?_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)")
	if err != nil {
		return BackupSummary{}, err
	}
	sourceDB.SetMaxOpenConns(1)
	_, execErr := sourceDB.ExecContext(ctx, "VACUUM INTO "+sqliteQuote(tmp))
	closeErr := sourceDB.Close()
	if execErr != nil {
		return BackupSummary{}, fmt.Errorf("sqlite backup snapshot: %w", execErr)
	}
	if closeErr != nil {
		return BackupSummary{}, closeErr
	}

	backup, err := sql.Open("sqlite", tmp+"?_pragma=busy_timeout(2000)")
	if err != nil {
		return BackupSummary{}, err
	}
	defer backup.Close()
	backup.SetMaxOpenConns(1)
	var integrity string
	if err := backup.QueryRowContext(ctx, "PRAGMA integrity_check").Scan(&integrity); err != nil {
		return BackupSummary{}, fmt.Errorf("verify backup integrity: %w", err)
	}
	if !strings.EqualFold(strings.TrimSpace(integrity), "ok") {
		return BackupSummary{}, fmt.Errorf("backup integrity check failed: %s", integrity)
	}
	summary := BackupSummary{Path: dest, Source: src}
	for _, item := range []struct {
		table  string
		target *int64
	}{
		{"sessions", &summary.Sessions},
		{"runs", &summary.Runs},
		{"events", &summary.Events},
		{"tracker_tasks", &summary.Tasks},
	} {
		var exists int
		if err := backup.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM sqlite_master WHERE type='table' AND name=?)`, item.table).Scan(&exists); err != nil {
			return BackupSummary{}, err
		}
		if exists == 0 {
			continue
		}
		if err := backup.QueryRowContext(ctx, "SELECT COUNT(*) FROM "+item.table).Scan(item.target); err != nil {
			return BackupSummary{}, err
		}
	}
	if err := backup.Close(); err != nil {
		return BackupSummary{}, err
	}
	if err := os.Rename(tmp, dest); err != nil {
		// Windows does not replace an existing destination, checked above.
		return BackupSummary{}, err
	}
	return summary, nil
}
