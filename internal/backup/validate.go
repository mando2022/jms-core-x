package backup

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	_ "modernc.org/sqlite"
)

const credentialV2AAD = "corex-device-action-credential-v2"
const credentialV2KeyPrefix = "COREX::DEVICE-ACTIONS::CREDENTIALS::V2\x00"
const telegramTokenStoragePrefix = "enc:v1:"
const telegramTokenKeyPrefix = "COREX::TELEGRAM::BOT-TOKEN::V1\x00"
const telegramTokenAAD = "corex-telegram-bot-token-v1"

// ValidateDataDir verifies a staged Core-X restore before the live system is quiesced.
// Besides SQLite structural integrity, it validates that auth_secret.bin can actually
// decrypt every stored V2 management password. This prevents a restore that appears
// healthy at the DB level but silently strands encrypted Management Access data.
func ValidateDataDir(dataDir string) error {
	for _, name := range []string{"ping.db", "trusted.db", "auth_secret.bin"} {
		path := filepath.Join(dataDir, name)
		st, err := os.Stat(path)
		if err != nil {
			return fmt.Errorf("staged restore missing %s: %w", name, err)
		}
		if st.IsDir() || st.Size() == 0 {
			return fmt.Errorf("staged restore invalid %s", name)
		}
	}

	secret, err := os.ReadFile(filepath.Join(dataDir, "auth_secret.bin"))
	if err != nil {
		return fmt.Errorf("read staged auth_secret.bin: %w", err)
	}
	if len(secret) < 32 {
		return errors.New("staged auth_secret.bin is too short")
	}

	for _, name := range []string{"ping.db", "trusted.db"} {
		db, err := sql.Open("sqlite", filepath.Join(dataDir, name))
		if err != nil {
			return fmt.Errorf("open staged %s: %w", name, err)
		}
		var result string
		qerr := db.QueryRow(`PRAGMA quick_check`).Scan(&result)
		_ = db.Close()
		if qerr != nil {
			return fmt.Errorf("quick_check %s: %w", name, qerr)
		}
		if strings.ToLower(strings.TrimSpace(result)) != "ok" {
			return fmt.Errorf("quick_check %s failed: %s", name, result)
		}
	}

	trustedPath := filepath.Join(dataDir, "trusted.db")
	if err := validateCredentialSecret(trustedPath, secret); err != nil {
		return err
	}
	if err := validateTelegramSecret(trustedPath, secret); err != nil {
		return err
	}
	return nil
}

func validateCredentialSecret(trustedDBPath string, secret []byte) error {
	db, err := sql.Open("sqlite", trustedDBPath)
	if err != nil {
		return fmt.Errorf("open staged trusted.db for credential validation: %w", err)
	}
	defer db.Close()

	checks := []struct {
		table string
		query string
	}{
		{"group_action_credentials", `SELECT password_enc FROM group_action_credentials WHERE lower(COALESCE(password_mode,''))='custom'`},
		{"device_action_credential_overrides", `SELECT password_enc FROM device_action_credential_overrides WHERE lower(COALESCE(password_mode,''))='custom'`},
	}

	for _, chk := range checks {
		rows, err := db.Query(chk.query)
		if err != nil {
			// Older but otherwise valid backups may not contain the Action Engine tables.
			// Missing optional tables therefore mean "nothing to validate", not corruption.
			if strings.Contains(strings.ToLower(err.Error()), "no such table") {
				continue
			}
			return fmt.Errorf("read staged %s: %w", chk.table, err)
		}
		for rows.Next() {
			var enc string
			if err := rows.Scan(&enc); err != nil {
				rows.Close()
				return fmt.Errorf("scan staged %s credential: %w", chk.table, err)
			}
			if err := decryptCredentialV2WithSecret(enc, secret); err != nil {
				rows.Close()
				return fmt.Errorf("credential_secret_mismatch:%s: %w", chk.table, err)
			}
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			return fmt.Errorf("iterate staged %s credentials: %w", chk.table, err)
		}
		rows.Close()
	}
	return nil
}

func decryptCredentialV2WithSecret(encoded string, secret []byte) error {
	sum := sha256.Sum256(append([]byte(credentialV2KeyPrefix), secret...))
	raw, err := base64.RawStdEncoding.DecodeString(strings.TrimSpace(encoded))
	if err != nil {
		return err
	}
	block, err := aes.NewCipher(sum[:])
	if err != nil {
		return err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return err
	}
	if len(raw) < gcm.NonceSize() {
		return errors.New("credential ciphertext too short")
	}
	_, err = gcm.Open(nil, raw[:gcm.NonceSize()], raw[gcm.NonceSize():], []byte(credentialV2AAD))
	if err != nil {
		return errors.New("credential decrypt failed")
	}
	return nil
}

func validateTelegramSecret(trustedDBPath string, secret []byte) error {
	db, err := sql.Open("sqlite", trustedDBPath)
	if err != nil {
		return fmt.Errorf("open staged trusted.db for telegram validation: %w", err)
	}
	defer db.Close()

	var stored string
	err = db.QueryRow(`SELECT COALESCE(bot_token,'') FROM notification_telegram_config WHERE id='telegram'`).Scan(&stored)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		// Older backups may predate Telegram entirely.
		if strings.Contains(strings.ToLower(err.Error()), "no such table") {
			return nil
		}
		return fmt.Errorf("read staged telegram config: %w", err)
	}
	stored = strings.TrimSpace(stored)
	if stored == "" || !strings.HasPrefix(stored, telegramTokenStoragePrefix) {
		// R2 and earlier plaintext tokens are accepted for backward compatibility;
		// R3 migrates them to encrypted storage on first successful load.
		return nil
	}

	encoded := strings.TrimPrefix(stored, telegramTokenStoragePrefix)
	raw, err := base64.RawStdEncoding.DecodeString(encoded)
	if err != nil {
		return errors.New("telegram_secret_mismatch: invalid ciphertext")
	}
	sum := sha256.Sum256(append([]byte(telegramTokenKeyPrefix), secret...))
	block, err := aes.NewCipher(sum[:])
	if err != nil {
		return err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return err
	}
	if len(raw) < gcm.NonceSize() {
		return errors.New("telegram_secret_mismatch: ciphertext too short")
	}
	if _, err := gcm.Open(nil, raw[:gcm.NonceSize()], raw[gcm.NonceSize():], []byte(telegramTokenAAD)); err != nil {
		return errors.New("telegram_secret_mismatch: decrypt failed")
	}
	return nil
}
