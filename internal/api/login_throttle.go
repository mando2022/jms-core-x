package api

import (
	"net"
	"net/http"
	"strings"
	"time"
)

const (
	loginFailureWindow = 2 * time.Minute
	loginBlockDuration = 2 * time.Minute
	loginFailureLimit  = 10
)

type loginFailureState struct {
	WindowStart  time.Time
	Failures     int
	BlockedUntil time.Time
}

func loginRemoteKey(r *http.Request) string {
	if r == nil {
		return "unknown"
	}
	host, _, err := net.SplitHostPort(strings.TrimSpace(r.RemoteAddr))
	if err == nil && host != "" {
		return host
	}
	return strings.TrimSpace(r.RemoteAddr)
}

func (s *Server) loginRetryAfter(r *http.Request, now time.Time) time.Duration {
	key := loginRemoteKey(r)
	s.loginMu.Lock()
	defer s.loginMu.Unlock()
	st := s.loginFailures[key]
	if !st.BlockedUntil.IsZero() && now.Before(st.BlockedUntil) {
		return st.BlockedUntil.Sub(now)
	}
	if !st.WindowStart.IsZero() && now.Sub(st.WindowStart) > loginFailureWindow {
		delete(s.loginFailures, key)
	}
	return 0
}

func (s *Server) recordLoginFailure(r *http.Request, now time.Time) {
	key := loginRemoteKey(r)
	s.loginMu.Lock()
	defer s.loginMu.Unlock()
	st := s.loginFailures[key]
	if st.WindowStart.IsZero() || now.Sub(st.WindowStart) > loginFailureWindow {
		st = loginFailureState{WindowStart: now}
	}
	st.Failures++
	if st.Failures >= loginFailureLimit {
		st.BlockedUntil = now.Add(loginBlockDuration)
	}
	s.loginFailures[key] = st
}

func (s *Server) clearLoginFailures(r *http.Request) {
	key := loginRemoteKey(r)
	s.loginMu.Lock()
	delete(s.loginFailures, key)
	s.loginMu.Unlock()
}
