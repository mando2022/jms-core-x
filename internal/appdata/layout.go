package appdata

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

type Layout struct {
	DataDir    string
	PingDBPath string
}

// Resolve returns one canonical Core-X data directory. Existing environment
// overrides remain compatible, but trusted/auth/backup now follow the same
// directory instead of independently resolving their paths.
func Resolve() Layout {
	if v := strings.TrimSpace(os.Getenv("COREX_DATA_DIR")); v != "" {
		dir := absOrClean(v)
		return Layout{DataDir: dir, PingDBPath: filepath.Join(dir, "ping.db")}
	}

	for _, key := range []string{"JMS_PING_DB_PATH", "PING_DB_PATH"} {
		if v := strings.TrimSpace(os.Getenv(key)); v != "" {
			// Legacy variables historically accepted a full file path. Core-X now
			// treats their directory as the override and canonicalizes the runtime
			// filename to ping.db so portable backup/restore has one invariant.
			p := absOrClean(v)
			dir := filepath.Dir(p)
			return Layout{DataDir: dir, PingDBPath: filepath.Join(dir, "ping.db")}
		}
	}

	cwdData := absOrClean(filepath.Join(".", "data"))
	exeData := ""
	if exe, err := os.Executable(); err == nil && exe != "" {
		low := strings.ToLower(exe)
		if !(strings.Contains(low, "go-build") || strings.Contains(low, string(os.PathSeparator)+"tmp"+string(os.PathSeparator)) || strings.HasPrefix(low, strings.ToLower(os.TempDir()))) {
			exeData = filepath.Join(filepath.Dir(exe), "data")
		}
	}

	if exeData == "" {
		return Layout{DataDir: cwdData, PingDBPath: filepath.Join(cwdData, "ping.db")}
	}
	exeData = absOrClean(exeData)

	// Prefer the directory that already contains the larger portion of Core-X
	// state. This preserves existing installations while converging on one path.
	exeScore := stateScore(exeData)
	cwdScore := stateScore(cwdData)
	chosen := exeData
	if cwdScore > exeScore {
		chosen = cwdData
	}
	return Layout{DataDir: chosen, PingDBPath: filepath.Join(chosen, "ping.db")}
}

// Prepare creates the canonical directory and copies only MISSING legacy state
// from the alternate historical data directory. Existing destination files are
// never overwritten.
func Prepare() (Layout, error) {
	l := Resolve()
	if err := os.MkdirAll(l.DataDir, 0o755); err != nil {
		return l, err
	}

	// Migrate a legacy custom PING_DB_PATH filename into canonical ping.db.
	// Never overwrite a canonical DB that already exists.
	if !fileExists(l.PingDBPath) {
		if legacy := legacyExplicitPingPath(); legacy != "" && !samePath(legacy, l.PingDBPath) && fileExists(legacy) {
			if err := copyFile(legacy, l.PingDBPath); err != nil {
				return l, fmt.Errorf("migrate legacy ping db: %w", err)
			}
			for _, suffix := range []string{"-wal", "-shm"} {
				if fileExists(legacy + suffix) {
					_ = copyFile(legacy+suffix, l.PingDBPath+suffix)
				}
			}
		}
	}

	candidates := legacyCandidates(l.DataDir)
	for _, srcDir := range candidates {
		if samePath(srcDir, l.DataDir) {
			continue
		}
		// SQLite sidecars are copied with their database when present so an
		// interrupted legacy WAL is not silently discarded during migration.
		for _, name := range []string{
			"trusted.db", "trusted.db-wal", "trusted.db-shm",
			"ping.db", "ping.db-wal", "ping.db-shm",
			"auth_users.json", "auth_secret.bin",
		} {
			src := filepath.Join(srcDir, name)
			dstName := name
			if name == "ping.db" {
				dstName = filepath.Base(l.PingDBPath)
			} else if strings.HasPrefix(name, "ping.db-") && filepath.Base(l.PingDBPath) != "ping.db" {
				dstName = filepath.Base(l.PingDBPath) + strings.TrimPrefix(name, "ping.db")
			}
			dst := filepath.Join(l.DataDir, dstName)
			if fileExists(dst) || !fileExists(src) {
				continue
			}
			if err := copyFile(src, dst); err != nil {
				return l, fmt.Errorf("migrate legacy data %s: %w", name, err)
			}
		}
	}
	return l, nil
}

func legacyExplicitPingPath() string {
	for _, key := range []string{"JMS_PING_DB_PATH", "PING_DB_PATH"} {
		if v := strings.TrimSpace(os.Getenv(key)); v != "" {
			return absOrClean(v)
		}
	}
	return ""
}

func legacyCandidates(chosen string) []string {
	out := []string{absOrClean(filepath.Join(".", "data"))}
	if exe, err := os.Executable(); err == nil && exe != "" {
		out = append(out, absOrClean(filepath.Join(filepath.Dir(exe), "data")))
	}
	return out
}

func stateScore(dir string) int {
	score := 0
	if fileExists(filepath.Join(dir, "ping.db")) {
		score += 8
	}
	if fileExists(filepath.Join(dir, "trusted.db")) {
		score += 8
	}
	if fileExists(filepath.Join(dir, "auth_users.json")) {
		score += 2
	}
	if fileExists(filepath.Join(dir, "auth_secret.bin")) {
		score += 1
	}
	return score
}

func copyFile(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	st, err := in.Stat()
	if err != nil {
		return err
	}
	if !st.Mode().IsRegular() {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return err
	}
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_EXCL|os.O_WRONLY, st.Mode().Perm())
	if err != nil {
		if os.IsExist(err) {
			return nil
		}
		return err
	}
	ok := false
	defer func() {
		_ = out.Close()
		if !ok {
			_ = os.Remove(dst)
		}
	}()
	if _, err := io.Copy(out, in); err != nil {
		return err
	}
	if err := out.Sync(); err != nil {
		return err
	}
	ok = true
	return nil
}

func fileExists(p string) bool { st, err := os.Stat(p); return err == nil && st.Mode().IsRegular() }
func samePath(a, b string) bool {
	return filepath.Clean(absOrClean(a)) == filepath.Clean(absOrClean(b))
}
func absOrClean(p string) string {
	if a, err := filepath.Abs(p); err == nil {
		return a
	}
	return filepath.Clean(p)
}
