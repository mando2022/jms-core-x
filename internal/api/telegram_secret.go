package api

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"discoverypro/internal/appdata"
)

const (
	telegramTokenStoragePrefix = "enc:v1:"
	telegramTokenKeyPrefix     = "COREX::TELEGRAM::BOT-TOKEN::V1\x00"
	telegramTokenAAD           = "corex-telegram-bot-token-v1"
)

func telegramTokenKey() ([]byte, error) {
	layout, err := appdata.Prepare()
	if err != nil {
		return nil, err
	}
	secret, err := os.ReadFile(filepath.Join(layout.DataDir, "auth_secret.bin"))
	if err != nil {
		return nil, fmt.Errorf("read auth secret: %w", err)
	}
	if len(secret) < 32 {
		return nil, errors.New("auth secret too short")
	}
	sum := sha256.Sum256(append([]byte(telegramTokenKeyPrefix), secret...))
	return sum[:], nil
}

func telegramEncryptToken(token string) (string, error) {
	token = strings.TrimSpace(token)
	if token == "" {
		return "", nil
	}
	key, err := telegramTokenKey()
	if err != nil {
		return "", err
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return "", err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return "", err
	}
	nonce := make([]byte, gcm.NonceSize())
	if _, err := io.ReadFull(rand.Reader, nonce); err != nil {
		return "", err
	}
	ct := gcm.Seal(nil, nonce, []byte(token), []byte(telegramTokenAAD))
	return telegramTokenStoragePrefix + base64.RawStdEncoding.EncodeToString(append(nonce, ct...)), nil
}

// telegramDecryptStoredToken accepts both R3 encrypted values and legacy R2
// plaintext values. legacy=true tells the caller that the row should be
// migrated in-place after a successful read.
func telegramDecryptStoredToken(stored string) (token string, legacy bool, err error) {
	stored = strings.TrimSpace(stored)
	if stored == "" {
		return "", false, nil
	}
	if !strings.HasPrefix(stored, telegramTokenStoragePrefix) {
		return stored, true, nil
	}

	encoded := strings.TrimPrefix(stored, telegramTokenStoragePrefix)
	raw, err := base64.RawStdEncoding.DecodeString(encoded)
	if err != nil {
		return "", false, errors.New("telegram token ciphertext is invalid")
	}
	key, err := telegramTokenKey()
	if err != nil {
		return "", false, err
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return "", false, err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return "", false, err
	}
	if len(raw) < gcm.NonceSize() {
		return "", false, errors.New("telegram token ciphertext is too short")
	}
	pt, err := gcm.Open(nil, raw[:gcm.NonceSize()], raw[gcm.NonceSize():], []byte(telegramTokenAAD))
	if err != nil {
		return "", false, errors.New("telegram token decrypt failed")
	}
	return string(pt), false, nil
}
