package backup

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

const (
	MaxZipFiles          = 5000
	MaxZipTotalBytes     = int64(500 << 20) // 500 MB uncompressed
	MaxZipSingleFileSize = int64(200 << 20) // 200 MB uncompressed per file
)

type backupMeta struct {
	Product       string   `json:"product"`
	Company       string   `json:"company"`
	BackupFormat  int      `json:"backup_format"`
	RequiredFiles []string `json:"required_files,omitempty"`
}

func RestoreFromZipReader(r io.ReaderAt, size int64, dataDir string) error {
	if r == nil || size <= 0 {
		return errors.New("invalid backup payload")
	}
	dataDir, _ = filepath.Abs(dataDir)

	zr, err := zip.NewReader(r, size)
	if err != nil {
		return err
	}

	tmp, err := os.MkdirTemp("", "corex-restore-*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmp)

	var (
		totalUncompressed int64
		fileCount         int
		metaFound         bool
		meta              backupMeta
	)

	for _, f := range zr.File {
		if f.Name == "meta.json" {
			rc, err := f.Open()
			if err != nil {
				return err
			}
			b, err := io.ReadAll(io.LimitReader(rc, 1<<20))
			rc.Close()
			if err != nil {
				return err
			}
			if err := json.Unmarshal(b, &meta); err != nil {
				return fmt.Errorf("invalid meta.json: %v", err)
			}
			metaFound = true
		}

		if !(f.Name == "meta.json" || strings.HasPrefix(f.Name, "payload/data/")) {
			continue
		}
		if f.FileInfo().IsDir() {
			continue
		}

		// Count even host-bound licensing entries that will be ignored. Otherwise
		// a legacy/malicious archive could bypass the archive file-count guard by
		// placing a very large number of entries under payload/data/licensing/.
		fileCount++
		if fileCount > MaxZipFiles {
			return fmt.Errorf("too many files in backup (max %d)", MaxZipFiles)
		}
		if isPortableLicensePath(f.Name) {
			// Older backups may contain host-bound licensing material. Ignore it on
			// restore so a backup cannot transplant another machine's identity.
			continue
		}

		uc := int64(f.UncompressedSize64)
		if uc > 0 {
			if uc > MaxZipSingleFileSize {
				return fmt.Errorf("file too large in backup: %s", f.Name)
			}
			totalUncompressed += uc
			if totalUncompressed > MaxZipTotalBytes {
				return fmt.Errorf("backup uncompressed size exceeds limit (%d bytes)", MaxZipTotalBytes)
			}
		}
	}

	if !metaFound {
		return errors.New("missing meta.json")
	}
	if strings.TrimSpace(meta.Product) != "core-x" {
		return errors.New("invalid backup product")
	}
	if strings.TrimSpace(meta.Company) != "JMS" {
		return errors.New("invalid backup company")
	}
	if meta.BackupFormat != 1 && meta.BackupFormat != 2 {
		return errors.New("unsupported backup format")
	}
	if meta.BackupFormat >= 2 {
		// Validate metadata-controlled file names before checking the required
		// baseline files. This makes malformed or traversal-style metadata fail
		// deterministically on every OS instead of being masked by a missing
		// baseline file such as auth_secret.bin. Required file names are archive
		// leaf names only; both slash styles and platform volume names are banned.
		for _, raw := range meta.RequiredFiles {
			if err := validateRequiredFileName(raw); err != nil {
				return err
			}
		}
	}

	payloadData := filepath.Join(tmp, "payload", "data")
	totalUncompressed = 0

	for _, f := range zr.File {
		if !(f.Name == "meta.json" || strings.HasPrefix(f.Name, "payload/data/")) {
			continue
		}
		if isPortableLicensePath(f.Name) {
			continue
		}

		clean := filepath.Clean(filepath.FromSlash(f.Name))
		if filepath.IsAbs(clean) || strings.HasPrefix(clean, ".."+string(os.PathSeparator)) || clean == ".." {
			return fmt.Errorf("invalid path in backup: %s", f.Name)
		}

		dstPath := filepath.Join(tmp, clean)

		tmpClean := filepath.Clean(tmp) + string(os.PathSeparator)
		dstClean := filepath.Clean(dstPath)
		if !strings.HasPrefix(dstClean+string(os.PathSeparator), tmpClean) && dstClean != filepath.Clean(tmp) {
			return fmt.Errorf("zip slip blocked: %s", f.Name)
		}

		if f.FileInfo().IsDir() {
			_ = os.MkdirAll(dstPath, 0o755)
			continue
		}

		rc, err := f.Open()
		if err != nil {
			return err
		}

		if err := os.MkdirAll(filepath.Dir(dstPath), 0o755); err != nil {
			rc.Close()
			return err
		}

		out, err := os.OpenFile(dstPath, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, f.Mode())
		if err != nil {
			rc.Close()
			return err
		}

		limited := io.LimitReader(rc, MaxZipSingleFileSize+1)
		n, err := io.Copy(out, limited)
		out.Close()
		rc.Close()
		if err != nil {
			return err
		}
		if n > MaxZipSingleFileSize {
			return fmt.Errorf("file too large while extracting: %s", f.Name)
		}

		totalUncompressed += n
		if totalUncompressed > MaxZipTotalBytes {
			return fmt.Errorf("backup extraction exceeds total size limit (%d bytes)", MaxZipTotalBytes)
		}
	}

	required := []string{"ping.db"}
	if meta.BackupFormat >= 2 {
		// Format 2 has a non-negotiable baseline. Metadata may add required
		// files, but it must never be able to weaken the invariant by omitting
		// trusted.db.
		required = []string{"ping.db", "trusted.db", "auth_secret.bin"}
		seen := map[string]bool{"ping.db": true, "trusted.db": true, "auth_secret.bin": true}
		for _, extra := range meta.RequiredFiles {
			extra = strings.TrimSpace(extra)
			if extra != "" && !seen[extra] {
				required = append(required, extra)
				seen[extra] = true
			}
		}
	}
	for _, name := range required {
		name = strings.TrimSpace(name)
		if err := validateRequiredFileName(name); err != nil {
			return err
		}
		if _, err := os.Stat(filepath.Join(payloadData, name)); err != nil {
			return fmt.Errorf("backup payload missing %s: %v", name, err)
		}
	}

	return RestoreFromDir(payloadData, dataDir)
}

func isPortableLicensePath(name string) bool {
	clean := strings.TrimPrefix(filepath.ToSlash(filepath.Clean(filepath.FromSlash(name))), "./")
	return clean == "payload/data/licensing" || strings.HasPrefix(clean, "payload/data/licensing/")
}

func validateRequiredFileName(raw string) error {
	name := strings.TrimSpace(raw)
	if name == "" || name == "." || name == ".." || strings.IndexByte(name, 0) >= 0 ||
		strings.ContainsAny(name, `/\\`) || filepath.VolumeName(name) != "" || filepath.Base(name) != name {
		return fmt.Errorf("invalid required file in backup metadata: %q", name)
	}
	return nil
}

func RestoreFromEncryptedReader(r io.ReaderAt, size int64, dataDir string, passphrase string) error {
	if r == nil || size <= 0 {
		return errors.New("invalid backup payload")
	}

	tmpZip, err := os.CreateTemp("", "corex-decrypted-*.zip")
	if err != nil {
		return err
	}
	defer os.Remove(tmpZip.Name())
	defer tmpZip.Close()

	if err := DecryptCxbToWriter(r, size, tmpZip, passphrase); err != nil {
		return err
	}

	st, err := tmpZip.Stat()
	if err != nil {
		return err
	}

	f, err := os.Open(tmpZip.Name())
	if err != nil {
		return err
	}
	defer f.Close()

	return RestoreFromZipReader(f, st.Size(), dataDir)
}

// Compatibility helpers
func decryptCxbToBytes(r io.ReaderAt, size int64, passphrase string) ([]byte, error) {
	b := make([]byte, size)
	if _, err := r.ReadAt(b, 0); err != nil {
		return nil, err
	}
	return DecryptCxb(b, passphrase)
}

func RestoreFromEncryptedBytes(container []byte, dataDir string, passphrase string) error {
	plain, err := DecryptCxb(container, passphrase)
	if err != nil {
		return err
	}
	r := bytes.NewReader(plain)
	return RestoreFromZipReader(r, int64(len(plain)), dataDir)
}
