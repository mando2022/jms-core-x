package backup

import (
	"archive/zip"
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	_ "modernc.org/sqlite"
)

type Meta struct {
	Product            string   `json:"product"`
	Company            string   `json:"company"`
	BackupFormat       int      `json:"backup_format"`
	CreatedAt          string   `json:"created_at"`
	CreatedWithVersion string   `json:"created_with_version"`
	SnapshotMode       string   `json:"snapshot_mode,omitempty"`
	RequiredFiles      []string `json:"required_files,omitempty"`
}

// CreateBackupToWriter creates a consistent snapshot first, then packages it.
// SQLite files are copied with VACUUM INTO so WAL activity cannot produce a
// torn backup. WAL/SHM sidecars are intentionally excluded from the package.
func CreateBackupToWriter(w io.Writer, dataDir string, appVersion string) error {
	dataDir, _ = filepath.Abs(dataDir)
	if st, err := os.Stat(dataDir); err != nil || !st.IsDir() {
		return fmt.Errorf("data directory not found: %s", dataDir)
	}
	for _, name := range []string{"ping.db", "trusted.db", "auth_secret.bin"} {
		if _, err := os.Stat(filepath.Join(dataDir, name)); err != nil {
			return fmt.Errorf("data directory missing %s: %v", name, err)
		}
	}

	snapshotDir, err := createConsistentSnapshot(dataDir)
	if err != nil {
		return err
	}
	defer os.RemoveAll(snapshotDir)

	zw := zip.NewWriter(w)

	meta := Meta{
		Product:            "core-x",
		Company:            "JMS",
		BackupFormat:       2,
		CreatedAt:          time.Now().UTC().Format(time.RFC3339),
		CreatedWithVersion: appVersion,
		SnapshotMode:       "sqlite-vacuum-into",
		RequiredFiles:      []string{"ping.db", "trusted.db", "auth_secret.bin"},
	}
	metaBytes, _ := json.MarshalIndent(meta, "", "  ")
	mf, err := zw.Create("meta.json")
	if err != nil {
		return err
	}
	if _, err := mf.Write(metaBytes); err != nil {
		return err
	}

	if err := filepath.Walk(snapshotDir, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(snapshotDir, path)
		zipPath := filepath.ToSlash(filepath.Join("payload", "data", rel))
		if info.IsDir() {
			if rel == "." {
				return nil
			}
			h, _ := zip.FileInfoHeader(info)
			h.Name = zipPath + "/"
			_, err := zw.CreateHeader(h)
			return err
		}
		h, err := zip.FileInfoHeader(info)
		if err != nil {
			return err
		}
		h.Name = zipPath
		h.Method = zip.Deflate
		fw, err := zw.CreateHeader(h)
		if err != nil {
			return err
		}
		in, err := os.Open(path)
		if err != nil {
			return err
		}
		_, cpErr := io.Copy(fw, in)
		closeErr := in.Close()
		if cpErr != nil {
			return cpErr
		}
		return closeErr
	}); err != nil {
		_ = zw.Close()
		return err
	}
	// zip.Writer.Close writes the central directory. Propagate that error so a
	// partially written archive is never reported as a successful backup.
	return zw.Close()
}

func createConsistentSnapshot(dataDir string) (string, error) {
	tmp, err := os.MkdirTemp("", "corex-snapshot-*")
	if err != nil {
		return "", err
	}
	ok := false
	defer func() {
		if !ok {
			_ = os.RemoveAll(tmp)
		}
	}()

	err = filepath.Walk(dataDir, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(dataDir, path)
		if rel == "." {
			return nil
		}
		// Licensing identity/token/state are host-bound security material, not
		// portable Core-X configuration. Never export them in system backups.
		if info.IsDir() && strings.EqualFold(filepath.Clean(rel), "licensing") {
			return filepath.SkipDir
		}
		dst := filepath.Join(tmp, rel)
		if info.IsDir() {
			return os.MkdirAll(dst, info.Mode().Perm())
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("symlink not allowed in data directory: %s", rel)
		}
		low := strings.ToLower(info.Name())
		if strings.HasSuffix(low, "-wal") || strings.HasSuffix(low, "-shm") || strings.HasSuffix(low, "-journal") {
			return nil
		}
		if strings.EqualFold(filepath.Ext(info.Name()), ".db") {
			return snapshotSQLite(path, dst)
		}
		return copyRegular(path, dst, info.Mode().Perm())
	})
	if err != nil {
		return "", err
	}
	ok = true
	return tmp, nil
}

func snapshotSQLite(src, dst string) error {
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return err
	}
	_ = os.Remove(dst)
	db, err := sql.Open("sqlite", src)
	if err != nil {
		return err
	}
	defer db.Close()
	_, _ = db.Exec(`PRAGMA busy_timeout=5000`)
	q := "VACUUM INTO '" + strings.ReplaceAll(dst, "'", "''") + "'"
	if _, err := db.Exec(q); err != nil {
		return fmt.Errorf("sqlite snapshot %s: %w", filepath.Base(src), err)
	}
	check, err := sql.Open("sqlite", dst)
	if err != nil {
		return err
	}
	defer check.Close()
	var result string
	if err := check.QueryRow(`PRAGMA quick_check`).Scan(&result); err != nil {
		return err
	}
	if strings.ToLower(strings.TrimSpace(result)) != "ok" {
		return fmt.Errorf("sqlite snapshot quick_check failed for %s: %s", filepath.Base(src), result)
	}
	return nil
}

func copyRegular(src, dst string, mode os.FileMode) error {
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return err
	}
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, mode)
	if err != nil {
		return err
	}
	_, cpErr := io.Copy(out, in)
	closeErr := out.Close()
	if cpErr != nil {
		return cpErr
	}
	return closeErr
}

func CreateEncryptedBackupToWriter(w io.Writer, dataDir string, appVersion string, passphrase string) error {
	tmpZip, err := os.CreateTemp("", "corex-backup-*.zip")
	if err != nil {
		return err
	}
	defer os.Remove(tmpZip.Name())
	defer tmpZip.Close()
	if err := CreateBackupToWriter(tmpZip, dataDir, appVersion); err != nil {
		return err
	}
	if _, err := tmpZip.Seek(0, 0); err != nil {
		return err
	}
	return EncryptCxbFromReader(w, tmpZip, -1, passphrase, defaultChunkSize)
}
