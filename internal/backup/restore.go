package backup

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sync"
	"time"
)

var restoreMu sync.Mutex

// RestoreFromDir replaces dataDir with payloadDir after taking an automatic backup (dataDir_prev).
// It is intentionally schema-agnostic: it restores the data directory as-is.
func RestoreFromDir(payloadDir string, dataDir string) error {
	restoreMu.Lock()
	defer restoreMu.Unlock()
	if trimSpace(payloadDir) == "" {
		return errors.New("missing payload path")
	}
	if trimSpace(dataDir) == "" {
		return errors.New("missing data directory")
	}

	payloadDir, _ = filepath.Abs(payloadDir)
	dataDir, _ = filepath.Abs(dataDir)

	st, err := os.Stat(payloadDir)
	if err != nil || !st.IsDir() {
		return fmt.Errorf("payload path is not a directory: %s", payloadDir)
	}
	if _, err := os.Stat(filepath.Join(payloadDir, "ping.db")); err != nil {
		return fmt.Errorf("payload missing ping.db: %v", err)
	}
	if samePath(payloadDir, dataDir) {
		return errors.New("payload path equals data directory")
	}

	// Licensing state is machine-bound and must follow the CURRENT host rather
	// than the portable backup payload. Preserve it outside the data directory
	// while the rest of Core-X state is swapped.
	preserveRoot, err := os.MkdirTemp("", "corex-host-state-*")
	if err != nil {
		return fmt.Errorf("prepare host-bound state preservation: %w", err)
	}
	defer os.RemoveAll(preserveRoot)
	preservedLicensing := false
	currentLicensing := filepath.Join(dataDir, "licensing")
	if st, statErr := os.Stat(currentLicensing); statErr == nil && st.IsDir() {
		if err := copyDir(currentLicensing, filepath.Join(preserveRoot, "licensing")); err != nil {
			return fmt.Errorf("preserve current licensing state: %w", err)
		}
		preservedLicensing = true
	}

	prev := dataDir + "_prev"
	// Keep previous restore snapshots (rotate if exists)
	if _, err := os.Stat(prev); err == nil {
		ts := time.Now().UTC().Format("20060102-150405")
		_ = renameWithRetry(prev, prev+"_"+ts)
	}

	if _, err := os.Stat(dataDir); err == nil {
		if err := renameWithRetry(dataDir, prev); err != nil {
			// Fallback (Windows/AV edge-cases): copy then delete
			if err2 := copyDir(dataDir, prev); err2 != nil {
				return fmt.Errorf("failed to move current data to backup: %v (copy fallback failed: %v)", err, err2)
			}
			_ = os.RemoveAll(dataDir)
		}
	}

	if err := copyDir(payloadDir, dataDir); err != nil {
		_ = os.RemoveAll(dataDir)
		if _, stErr := os.Stat(prev); stErr == nil {
			_ = os.Rename(prev, dataDir)
		}
		return err
	}

	// Never accept licensing material from a restore payload, including callers
	// that bypass the ZIP extractor. Restore only the identity/token/state that
	// belonged to this host immediately before the data swap.
	_ = os.RemoveAll(filepath.Join(dataDir, "licensing"))
	if preservedLicensing {
		if err := copyDir(filepath.Join(preserveRoot, "licensing"), filepath.Join(dataDir, "licensing")); err != nil {
			_ = os.RemoveAll(dataDir)
			if _, stErr := os.Stat(prev); stErr == nil {
				_ = os.Rename(prev, dataDir)
			}
			return fmt.Errorf("restore current licensing state: %w", err)
		}
	}

	return nil
}

func copyDir(src, dst string) error {
	return filepath.Walk(src, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(src, path)
		target := filepath.Join(dst, rel)

		if info.IsDir() {
			return os.MkdirAll(target, info.Mode())
		}

		if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
			return err
		}

		in, err := os.Open(path)
		if err != nil {
			return err
		}
		defer in.Close()

		out, err := os.OpenFile(target, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, info.Mode())
		if err != nil {
			return err
		}
		defer out.Close()

		_, err = io.Copy(out, in)
		return err
	})
}

func samePath(a, b string) bool {
	aa, _ := filepath.Abs(a)
	bb, _ := filepath.Abs(b)
	return filepath.Clean(aa) == filepath.Clean(bb)
}

func trimSpace(s string) string {
	i := 0
	j := len(s)
	for i < j && (s[i] == ' ' || s[i] == '\t' || s[i] == '\n' || s[i] == '\r') {
		i++
	}
	for j > i && (s[j-1] == ' ' || s[j-1] == '\t' || s[j-1] == '\n' || s[j-1] == '\r') {
		j--
	}
	return s[i:j]
}

func renameWithRetry(oldPath, newPath string) error {
	var last error
	for i := 0; i < 6; i++ {
		if err := os.Rename(oldPath, newPath); err != nil {
			last = err
			time.Sleep(200 * time.Millisecond)
			continue
		}
		return nil
	}
	return last
}
