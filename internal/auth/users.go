package auth

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

const (
	pbkdf2Iters = 200_000
	keyLen      = 32
	saltLen     = 16
)

var (
	ErrUserExists      = errors.New("user already exists")
	ErrUserNotFound    = errors.New("user not found")
	ErrBadCredentials  = errors.New("bad credentials")
	ErrInvalidUsername = errors.New("invalid username")
)

type User struct {
	Username   string   `json:"username"`
	Disabled   bool     `json:"disabled"`
	SaltB64    string   `json:"salt_b64"`
	HashB64    string   `json:"hash_b64"`
	Role       string   `json:"role"` // "admin" | "operator" | "viewer"
	Perms      []string `json:"perms,omitempty"`
	CreatedUTC string   `json:"created_utc"`
}

type Store struct {
	mu       sync.Mutex
	filePath string
	users    map[string]User
	secret   []byte
}

func NewStore(dataDir string) (*Store, error) {
	dataDir, _ = filepath.Abs(dataDir)
	if err := os.MkdirAll(dataDir, 0o755); err != nil {
		return nil, err
	}
	s := &Store{
		filePath: filepath.Join(dataDir, "auth_users.json"),
		users:    map[string]User{},
	}
	if err := s.load(); err != nil {
		return nil, err
	}
	sec, err := loadOrCreateSecret(filepath.Join(dataDir, "auth_secret.bin"))
	if err != nil {
		return nil, err
	}
	s.secret = sec
	return s, nil
}

func (s *Store) HasAnyUser() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.users) > 0
}

func (s *Store) BootstrapAdmin(username, password string) error {
	if strings.TrimSpace(username) == "" || len(username) < 3 || len(username) > 64 {
		return ErrInvalidUsername
	}
	username = strings.ToLower(strings.TrimSpace(username))

	s.mu.Lock()
	defer s.mu.Unlock()

	if len(s.users) > 0 {
		return ErrUserExists
	}
	u, err := makeUser(username, password, "admin")
	if err != nil {
		return err
	}
	s.users[username] = u
	return s.saveLocked()
}

func (s *Store) Authenticate(username, password string) (User, error) {
	username = strings.ToLower(strings.TrimSpace(username))
	s.mu.Lock()
	u, ok := s.users[username]
	s.mu.Unlock()
	if !ok {
		return User{}, ErrBadCredentials
	}

	salt, err := base64.StdEncoding.DecodeString(u.SaltB64)
	if err != nil {
		return User{}, ErrBadCredentials
	}
	want, err := base64.StdEncoding.DecodeString(u.HashB64)
	if err != nil {
		return User{}, ErrBadCredentials
	}

	got := pbkdf2SHA256(append([]byte("COREX::AUTH::"), []byte(password)...), salt, pbkdf2Iters, keyLen)
	if u.Disabled {
		return User{}, ErrBadCredentials
	}

	if !hmac.Equal(got, want) {
		return User{}, ErrBadCredentials
	}
	return u, nil
}

func (s *Store) Sign(data []byte) []byte {
	m := hmac.New(sha256.New, s.secret)
	m.Write(data)
	return m.Sum(nil)
}

func (s *Store) Verify(data, sig []byte) bool {
	want := s.Sign(data)
	return hmac.Equal(want, sig)
}

func (s *Store) load() error {
	s.mu.Lock()
	defer s.mu.Unlock()

	b, err := os.ReadFile(s.filePath)
	if err != nil {
		if os.IsNotExist(err) {
			s.users = map[string]User{}
			return nil
		}
		return err
	}
	// Imported/packaged files may carry permissive archive modes. Tighten the
	// credential database whenever it is successfully opened.
	_ = os.Chmod(s.filePath, 0o600)
	var arr []User
	if err := json.Unmarshal(b, &arr); err != nil {
		return err
	}
	s.users = map[string]User{}
	for _, u := range arr {
		s.users[strings.ToLower(u.Username)] = u
	}
	return nil
}

func (s *Store) saveLocked() error {
	var arr []User
	for _, u := range s.users {
		arr = append(arr, u)
	}
	b, err := json.MarshalIndent(arr, "", "  ")
	if err != nil {
		return err
	}
	tmp := s.filePath + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, s.filePath)
}

func makeUser(username, password, role string) (User, error) {
	if len(password) < 8 {
		return User{}, fmt.Errorf("password too short (min 8)")
	}
	if !isValidRole(role) {
		return User{}, fmt.Errorf("invalid role")
	}
	role = normalizeRole(role)
	salt := make([]byte, saltLen)
	if _, err := io.ReadFull(rand.Reader, salt); err != nil {
		return User{}, err
	}
	hash := pbkdf2SHA256(append([]byte("COREX::AUTH::"), []byte(password)...), salt, pbkdf2Iters, keyLen)

	return User{
		Username:   username,
		SaltB64:    base64.StdEncoding.EncodeToString(salt),
		HashB64:    base64.StdEncoding.EncodeToString(hash),
		Role:       role,
		CreatedUTC: time.Now().UTC().Format(time.RFC3339),
	}, nil
}

func loadOrCreateSecret(path string) ([]byte, error) {
	if b, err := os.ReadFile(path); err == nil && len(b) >= 32 {
		_ = os.Chmod(path, 0o600)
		return b, nil
	}
	sec := make([]byte, 64)
	if _, err := io.ReadFull(rand.Reader, sec); err != nil {
		return nil, err
	}
	if err := os.WriteFile(path, sec, 0o600); err != nil {
		return nil, err
	}
	return sec, nil
}

func (s *Store) ChangePassword(username, oldPassword, newPassword string) error {
	username = strings.ToLower(strings.TrimSpace(username))

	// Authenticate first (also checks disabled).
	_, err := s.Authenticate(username, oldPassword)
	if err != nil {
		return ErrBadCredentials
	}

	return s.SetPassword(username, newPassword)
}

func (s *Store) SetPassword(username, newPassword string) error {
	username = strings.ToLower(strings.TrimSpace(username))

	if len(newPassword) < 8 {
		return fmt.Errorf("password too short (min 8)")
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	u, ok := s.users[username]
	if !ok {
		return ErrUserNotFound
	}

	// rotate salt+hash (keep role/disabled/created)
	salt := make([]byte, saltLen)
	if _, err := io.ReadFull(rand.Reader, salt); err != nil {
		return err
	}
	hash := pbkdf2SHA256(append([]byte("COREX::AUTH::"), []byte(newPassword)...), salt, pbkdf2Iters, keyLen)
	u.SaltB64 = base64.StdEncoding.EncodeToString(salt)
	u.HashB64 = base64.StdEncoding.EncodeToString(hash)
	s.users[username] = u
	return s.saveLocked()
}

// --- minimal PBKDF2 (same as backup crypto) ---

func pbkdf2SHA256(password, salt []byte, iter, keyLen int) []byte {
	hLen := 32
	numBlocks := (keyLen + hLen - 1) / hLen
	var dk []byte
	for block := 1; block <= numBlocks; block++ {
		t := pbkdf2F(password, salt, iter, uint32(block))
		dk = append(dk, t...)
	}
	return dk[:keyLen]
}

func pbkdf2F(password, salt []byte, iter int, blockIndex uint32) []byte {
	b := make([]byte, len(salt)+4)
	copy(b, salt)
	binaryBigEndianPutUint32(b[len(salt):], blockIndex)

	u := hmacSHA256(password, b)
	out := make([]byte, len(u))
	copy(out, u)

	for i := 1; i < iter; i++ {
		u = hmacSHA256(password, u)
		for j := range out {
			out[j] ^= u[j]
		}
	}
	return out
}

func hmacSHA256(key, data []byte) []byte {
	mac := hmac.New(sha256.New, key)
	mac.Write(data)
	return mac.Sum(nil)
}

func binaryBigEndianPutUint32(b []byte, v uint32) {
	_ = b[3]
	b[0] = byte(v >> 24)
	b[1] = byte(v >> 16)
	b[2] = byte(v >> 8)
	b[3] = byte(v)
}

type SafeUser struct {
	Username   string `json:"username"`
	Role       string `json:"role"`
	Disabled   bool   `json:"disabled"`
	CreatedUTC string `json:"created_utc"`
}

func (s *Store) ListSafeUsers() []SafeUser {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]SafeUser, 0, len(s.users))
	for _, u := range s.users {
		out = append(out, SafeUser{
			Username:   u.Username,
			Role:       u.Role,
			Disabled:   u.Disabled,
			CreatedUTC: u.CreatedUTC,
		})
	}
	return out
}

func (s *Store) CreateUser(username, password, role string) error {
	if strings.TrimSpace(username) == "" || len(username) < 3 || len(username) > 64 {
		return ErrInvalidUsername
	}
	username = strings.ToLower(strings.TrimSpace(username))

	s.mu.Lock()
	defer s.mu.Unlock()

	if _, ok := s.users[username]; ok {
		return ErrUserExists
	}
	if !isValidRole(role) {
		return fmt.Errorf("invalid role")
	}
	role = normalizeRole(role)
	u, err := makeUser(username, password, role)
	if err != nil {
		return err
	}
	s.users[username] = u
	return s.saveLocked()
}

func (s *Store) SetDisabled(username string, disabled bool) error {
	username = strings.ToLower(strings.TrimSpace(username))
	s.mu.Lock()
	defer s.mu.Unlock()

	u, ok := s.users[username]
	if !ok {
		return ErrUserNotFound
	}
	if strings.ToLower(u.Role) == "admin" {
		// safety: prevent disabling admin here
		return errors.New("cannot disable admin")
	}
	u.Disabled = disabled
	s.users[username] = u
	return s.saveLocked()
}

func isValidRole(role string) bool {
	switch strings.ToLower(strings.TrimSpace(role)) {
	case "admin", "operator", "viewer", "user":
		return true
	default:
		return false
	}
}

func normalizeRole(role string) string {
	role = strings.ToLower(strings.TrimSpace(role))
	if role == "user" {
		return "operator"
	}
	return role
}

func (s *Store) SetRole(username, role string) error {
	username = strings.ToLower(strings.TrimSpace(username))
	role = normalizeRole(role)
	if !isValidRole(role) {
		return fmt.Errorf("invalid role")
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	u, ok := s.users[username]
	if !ok {
		return ErrUserNotFound
	}
	if strings.ToLower(u.Role) == "admin" {
		return errors.New("cannot change admin role")
	}
	u.Role = role
	s.users[username] = u
	return s.saveLocked()
}
