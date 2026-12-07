package auth

import (
	"crypto/rand"
	"encoding/hex"
	"net/http"
	"strings"
	"sync"
	"time"
)

type Session struct {
	ID       string
	Username string
	Role     string
	Expires  time.Time
}

type SessionManager struct {
	mu       sync.Mutex
	sessions map[string]Session
	ttl      time.Duration
}

const cookieName = "corex_session"

func NewSessionManager(_ *Store) *SessionManager {
	return &SessionManager{
		sessions: map[string]Session{},
		ttl:      24 * time.Hour,
	}
}

func (sm *SessionManager) Create(w http.ResponseWriter, u User) (Session, error) {
	return sm.CreateSecure(w, u, false)
}

// CreateSecure is identical to Create but allows HTTPS callers to mark the
// session cookie Secure. Create remains for backward compatibility with tests
// and non-HTTP callers.
func (sm *SessionManager) CreateSecure(w http.ResponseWriter, u User, secure bool) (Session, error) {
	id := randomID(32)
	s := Session{
		ID:       id,
		Username: u.Username,
		Role:     normalizeRole(u.Role),
		Expires:  time.Now().UTC().Add(sm.ttl),
	}

	sm.mu.Lock()
	sm.sessions[id] = s
	sm.mu.Unlock()

	http.SetCookie(w, &http.Cookie{
		Name:     cookieName,
		Value:    id,
		Path:     "/",
		HttpOnly: true,
		Secure:   secure,
		SameSite: http.SameSiteLaxMode,
	})
	return s, nil
}

func (sm *SessionManager) Destroy(w http.ResponseWriter, r *http.Request) {
	sm.DestroySecure(w, r, false)
}

func (sm *SessionManager) DestroySecure(w http.ResponseWriter, r *http.Request, secure bool) {
	id := sm.getCookie(r)
	if id != "" {
		sm.mu.Lock()
		delete(sm.sessions, id)
		sm.mu.Unlock()
	}
	http.SetCookie(w, &http.Cookie{
		Name:     cookieName,
		Value:    "",
		Path:     "/",
		MaxAge:   -1,
		HttpOnly: true,
		Secure:   secure,
		SameSite: http.SameSiteLaxMode,
	})
}

func (sm *SessionManager) Get(r *http.Request) (Session, bool) {
	id := sm.getCookie(r)
	if id == "" {
		return Session{}, false
	}
	sm.mu.Lock()
	s, ok := sm.sessions[id]
	if ok && time.Now().UTC().After(s.Expires) {
		delete(sm.sessions, id)
		ok = false
	}
	sm.mu.Unlock()
	return s, ok
}

func (sm *SessionManager) RequireRole(roles []string, next http.HandlerFunc) http.HandlerFunc {
	roleSet := map[string]bool{}
	for _, r := range roles {
		roleSet[strings.ToLower(strings.TrimSpace(r))] = true
	}
	return func(w http.ResponseWriter, r *http.Request) {
		sess, ok := sm.Get(r)
		if !ok {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		if !roleSet[strings.ToLower(strings.TrimSpace(sess.Role))] {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		next(w, r)
	}
}

func (sm *SessionManager) RequireAdmin(next http.HandlerFunc) http.HandlerFunc {
	return sm.RequireRole([]string{"admin"}, next)
}

func (sm *SessionManager) getCookie(r *http.Request) string {
	c, err := r.Cookie(cookieName)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(c.Value)
}

func (sm *SessionManager) InvalidateUser(username string) {
	username = strings.ToLower(strings.TrimSpace(username))
	sm.mu.Lock()
	defer sm.mu.Unlock()
	for id, s := range sm.sessions {
		if strings.ToLower(s.Username) == username {
			delete(sm.sessions, id)
		}
	}
}

func randomID(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}
