package licenseserver

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"discoverypro/internal/licensing"
	_ "modernc.org/sqlite"
)

const (
	defaultRequestSkew = 10 * time.Minute
	defaultLease       = 144 * time.Hour
)

var rawB64 = base64.RawURLEncoding

type Config struct {
	DBPath        string
	Product       string
	SigningKey    ed25519.PrivateKey
	RequestSkew   time.Duration
	LeaseDuration time.Duration
	Now           func() time.Time
}

type Server struct {
	db            *sql.DB
	product       string
	signingKey    ed25519.PrivateKey
	requestSkew   time.Duration
	leaseDuration time.Duration
	now           func() time.Time
	limiter       *rateLimiter
}

type License struct {
	LicenseID  string `json:"license_id"`
	CustomerID string `json:"customer_id,omitempty"`
	Plan       string `json:"plan"`
	Status     string `json:"status"`
	StartsAt   string `json:"starts_at"`
	ExpiresAt  string `json:"expires_at"`
	HostID     string `json:"host_id,omitempty"`
	LastSeenAt string `json:"last_seen_at,omitempty"`
}

type AuditEvent struct {
	ID        int64  `json:"id"`
	LicenseID string `json:"license_id,omitempty"`
	Action    string `json:"action"`
	Actor     string `json:"actor,omitempty"`
	Reason    string `json:"reason,omitempty"`
	MetaJSON  string `json:"meta_json,omitempty"`
	CreatedAt string `json:"created_at"`
}

func Open(cfg Config) (*Server, error) {
	if strings.TrimSpace(cfg.DBPath) == "" {
		return nil, errors.New("license server database path is required")
	}
	if cfg.Product == "" {
		cfg.Product = licensing.ProductID
	}
	if len(cfg.SigningKey) != ed25519.PrivateKeySize {
		return nil, errors.New("valid Ed25519 signing key is required")
	}
	if cfg.RequestSkew <= 0 {
		cfg.RequestSkew = defaultRequestSkew
	}
	if cfg.LeaseDuration <= 0 || cfg.LeaseDuration > defaultLease {
		cfg.LeaseDuration = defaultLease
	}
	if cfg.Now == nil {
		cfg.Now = func() time.Time { return time.Now().UTC() }
	}
	// The license database contains customer, host-binding and audit metadata.
	// Keep its directory/private file restrictive by default when a normal
	// filesystem path is used. SQLite URI DSNs are left to the caller.
	if !strings.HasPrefix(strings.ToLower(cfg.DBPath), "file:") {
		dir := filepath.Dir(cfg.DBPath)
		if dir != "." && strings.TrimSpace(dir) != "" {
			if err := os.MkdirAll(dir, 0o700); err != nil {
				return nil, err
			}
		}
	}
	db, err := sql.Open("sqlite", cfg.DBPath)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	if _, err := db.Exec(`PRAGMA busy_timeout=5000; PRAGMA foreign_keys=ON; PRAGMA journal_mode=WAL;`); err != nil {
		_ = db.Close()
		return nil, err
	}
	if !strings.HasPrefix(strings.ToLower(cfg.DBPath), "file:") {
		// Best effort on platforms where POSIX mode bits are not authoritative
		// (notably Windows); ACL hardening remains a deployment responsibility.
		_ = os.Chmod(cfg.DBPath, 0o600)
	}
	s := &Server{db: db, product: cfg.Product, signingKey: cfg.SigningKey, requestSkew: cfg.RequestSkew, leaseDuration: cfg.LeaseDuration, now: cfg.Now, limiter: newRateLimiter()}
	if err := s.ensureSchema(); err != nil {
		_ = db.Close()
		return nil, err
	}
	return s, nil
}

func (s *Server) Close() error {
	if s == nil || s.db == nil {
		return nil
	}
	return s.db.Close()
}

func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/healthz", s.handleHealth)
	mux.HandleFunc("/api/v1/license/activate", s.handleActivate)
	mux.HandleFunc("/api/v1/license/refresh", s.handleRefresh)
	return mux
}

func (s *Server) ensureSchema() error {
	schema := []string{
		`CREATE TABLE IF NOT EXISTS licenses (
            license_id TEXT PRIMARY KEY,
            customer_id TEXT NOT NULL DEFAULT '',
            plan TEXT NOT NULL CHECK(plan IN ('trial','monthly','annual')),
            status TEXT NOT NULL CHECK(status IN ('active','suspended','revoked')),
            starts_at TEXT NOT NULL,
            expires_at TEXT NOT NULL,
            created_at TEXT NOT NULL,
            updated_at TEXT NOT NULL
        )`,
		`CREATE TABLE IF NOT EXISTS host_bindings (
            id INTEGER PRIMARY KEY AUTOINCREMENT,
            license_id TEXT NOT NULL REFERENCES licenses(license_id) ON DELETE CASCADE,
            host_id TEXT NOT NULL,
            fingerprint_version INTEGER NOT NULL DEFAULT 0,
            fingerprint_json TEXT NOT NULL DEFAULT '{}',
            device_public_key TEXT NOT NULL,
            install_id TEXT NOT NULL,
            first_activated_at TEXT NOT NULL,
            last_seen_at TEXT NOT NULL,
            client_version TEXT NOT NULL DEFAULT '',
            active INTEGER NOT NULL DEFAULT 1,
            rebind_reason TEXT NOT NULL DEFAULT ''
        )`,
		`CREATE UNIQUE INDEX IF NOT EXISTS ux_host_bindings_license_active ON host_bindings(license_id) WHERE active=1`,
		`CREATE INDEX IF NOT EXISTS ix_host_bindings_host_active ON host_bindings(host_id,active)`,
		`CREATE TABLE IF NOT EXISTS trials (
            host_id TEXT PRIMARY KEY,
            license_id TEXT NOT NULL,
            trial_started_at TEXT NOT NULL,
            trial_expires_at TEXT NOT NULL,
            created_at TEXT NOT NULL
        )`,
		`CREATE TABLE IF NOT EXISTS replay_nonces (
            device_public_key TEXT NOT NULL,
            nonce TEXT NOT NULL,
            seen_at TEXT NOT NULL,
            PRIMARY KEY(device_public_key,nonce)
        )`,
		`CREATE TABLE IF NOT EXISTS activation_codes (
            code_hash TEXT PRIMARY KEY,
            customer_id TEXT NOT NULL DEFAULT '',
            plan TEXT NOT NULL CHECK(plan IN ('trial','monthly','annual')),
            term_count INTEGER NOT NULL DEFAULT 1,
            created_at TEXT NOT NULL,
            used_at TEXT NOT NULL DEFAULT '',
            license_id TEXT NOT NULL DEFAULT '',
            purpose TEXT NOT NULL DEFAULT 'new' CHECK(purpose IN ('new','rebind')),
            target_license_id TEXT NOT NULL DEFAULT '',
            reason TEXT NOT NULL DEFAULT ''
        )`,
		`CREATE TABLE IF NOT EXISTS license_audit (
            id INTEGER PRIMARY KEY AUTOINCREMENT,
            license_id TEXT NOT NULL DEFAULT '',
            action TEXT NOT NULL,
            actor TEXT NOT NULL DEFAULT '',
            reason TEXT NOT NULL DEFAULT '',
            meta_json TEXT NOT NULL DEFAULT '{}',
            created_at TEXT NOT NULL
        )`,
	}
	for _, q := range schema {
		if _, err := s.db.Exec(q); err != nil {
			return err
		}
	}
	return nil
}

func (s *Server) handleHealth(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	var one int
	if err := s.db.QueryRow(`SELECT 1`).Scan(&one); err != nil {
		http.Error(w, "database unavailable", http.StatusServiceUnavailable)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "product": s.product})
}

func (s *Server) handleActivate(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	if !s.limiter.Allow(clientIP(r), "activate", 30, time.Minute, s.now()) {
		http.Error(w, "rate limit exceeded", http.StatusTooManyRequests)
		return
	}
	var req licensing.ActivationRequest
	if err := decodeStrictJSON(w, r, &req); err != nil {
		http.Error(w, "invalid request: "+err.Error(), http.StatusBadRequest)
		return
	}
	token, err := s.Activate(r.Context(), req)
	if err != nil {
		writeLicenseError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, licensing.LicenseResponse{Token: token})
}

func (s *Server) handleRefresh(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	if !s.limiter.Allow(clientIP(r), "refresh", 120, time.Minute, s.now()) {
		http.Error(w, "rate limit exceeded", http.StatusTooManyRequests)
		return
	}
	var req licensing.RefreshRequest
	if err := decodeStrictJSON(w, r, &req); err != nil {
		http.Error(w, "invalid request: "+err.Error(), http.StatusBadRequest)
		return
	}
	token, err := s.Refresh(r.Context(), req)
	if err != nil {
		writeLicenseError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, licensing.LicenseResponse{Token: token})
}

func (s *Server) Activate(ctx context.Context, req licensing.ActivationRequest) (string, error) {
	now := s.now().UTC()
	if err := s.validateActivationRequest(req, now); err != nil {
		return "", err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return "", err
	}
	defer tx.Rollback()
	if err := consumeNonce(tx, req.DevicePublicKey, req.Nonce, now); err != nil {
		return "", err
	}
	if _, err := tx.Exec(`DELETE FROM replay_nonces WHERE seen_at < ?`, now.Add(-24*time.Hour).Format(time.RFC3339Nano)); err != nil {
		return "", err
	}

	var lic licenseRow
	allowHostMove := false
	rebindReason := ""
	code := strings.TrimSpace(req.ActivationCode)
	if code == "" {
		lic, err = findExistingHostLicenseTx(tx, req.HostID)
		if errors.Is(err, sql.ErrNoRows) {
			lic, err = s.activateTrialTx(tx, req, now)
		}
	} else {
		lic, allowHostMove, rebindReason, err = s.activateCodeTx(tx, req, code, now)
	}
	if err != nil {
		return "", err
	}
	if lic.Status != "active" {
		return "", fmt.Errorf("license_%s", lic.Status)
	}
	if !now.Before(lic.ExpiresAt) {
		return "", errors.New("license_expired")
	}
	if err := s.bindRequestTx(tx, lic.LicenseID, req, now, allowHostMove, rebindReason); err != nil {
		return "", err
	}
	if err := auditTx(tx, lic.LicenseID, "activation", "client", "", map[string]any{"host_id": req.HostID, "install_id": req.InstallID, "version": req.Version, "plan": lic.Plan}, now); err != nil {
		return "", err
	}
	token, err := s.signToken(lic, req.HostID, req.DevicePublicKey, now)
	if err != nil {
		return "", err
	}
	if err := tx.Commit(); err != nil {
		return "", err
	}
	return token, nil
}

func (s *Server) Refresh(ctx context.Context, req licensing.RefreshRequest) (string, error) {
	now := s.now().UTC()
	if err := s.validateRefreshRequest(req, now); err != nil {
		return "", err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return "", err
	}
	defer tx.Rollback()
	if err := consumeNonce(tx, req.DevicePublicKey, req.Nonce, now); err != nil {
		return "", err
	}
	if _, err := tx.Exec(`DELETE FROM replay_nonces WHERE seen_at < ?`, now.Add(-24*time.Hour).Format(time.RFC3339Nano)); err != nil {
		return "", err
	}
	lic, err := loadLicenseTx(tx, req.LicenseID)
	if err != nil {
		return "", err
	}
	if lic.Status != "active" {
		return "", fmt.Errorf("license_%s", lic.Status)
	}
	if !now.Before(lic.ExpiresAt) {
		return "", errors.New("license_expired")
	}
	var hostID, deviceKey string
	err = tx.QueryRow(`SELECT host_id,device_public_key FROM host_bindings WHERE license_id=? AND active=1`, lic.LicenseID).Scan(&hostID, &deviceKey)
	if errors.Is(err, sql.ErrNoRows) {
		return "", errors.New("license_not_bound")
	}
	if err != nil {
		return "", err
	}
	if hostID != req.HostID || deviceKey != req.DevicePublicKey {
		return "", errors.New("license_binding_mismatch")
	}
	if _, err := tx.Exec(`UPDATE host_bindings SET last_seen_at=?, client_version=? WHERE license_id=? AND active=1`, now.Format(time.RFC3339Nano), req.Version, lic.LicenseID); err != nil {
		return "", err
	}
	if err := auditTx(tx, lic.LicenseID, "refresh", "client", "", map[string]any{"host_id": req.HostID, "version": req.Version}, now); err != nil {
		return "", err
	}
	token, err := s.signToken(lic, req.HostID, req.DevicePublicKey, now)
	if err != nil {
		return "", err
	}
	if err := tx.Commit(); err != nil {
		return "", err
	}
	return token, nil
}

type licenseRow struct {
	LicenseID, CustomerID, Plan, Status string
	StartsAt, ExpiresAt                 time.Time
}

func findExistingHostLicenseTx(tx *sql.Tx, hostID string) (licenseRow, error) {
	var l licenseRow
	var startsRaw, expiresRaw string
	err := tx.QueryRow(`SELECT l.license_id,l.customer_id,l.plan,l.status,l.starts_at,l.expires_at
		FROM host_bindings b JOIN licenses l ON l.license_id=b.license_id
		WHERE b.host_id=? AND b.active=1
		ORDER BY CASE WHEN l.plan='trial' THEN 1 ELSE 0 END, l.updated_at DESC LIMIT 1`, hostID).Scan(&l.LicenseID, &l.CustomerID, &l.Plan, &l.Status, &startsRaw, &expiresRaw)
	if err != nil {
		return l, err
	}
	l.StartsAt, err = time.Parse(time.RFC3339Nano, startsRaw)
	if err != nil {
		return l, err
	}
	l.ExpiresAt, err = time.Parse(time.RFC3339Nano, expiresRaw)
	return l, err
}

func (s *Server) activateTrialTx(tx *sql.Tx, req licensing.ActivationRequest, now time.Time) (licenseRow, error) {
	var trialLicenseID, startedRaw, expiresRaw string
	err := tx.QueryRow(`SELECT license_id,trial_started_at,trial_expires_at FROM trials WHERE host_id=?`, req.HostID).Scan(&trialLicenseID, &startedRaw, &expiresRaw)
	if err == nil {
		lic, e := loadLicenseTx(tx, trialLicenseID)
		if e != nil {
			return licenseRow{}, e
		}
		if !now.Before(lic.ExpiresAt) {
			return licenseRow{}, errors.New("trial_already_used")
		}
		return lic, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return licenseRow{}, err
	}
	licenseID, err := newLicenseID("TRIAL")
	if err != nil {
		return licenseRow{}, err
	}
	expires := addCalendarMonthsClamp(now, 6)
	nowRaw, expRaw := now.Format(time.RFC3339Nano), expires.Format(time.RFC3339Nano)
	if _, err := tx.Exec(`INSERT INTO licenses(license_id,customer_id,plan,status,starts_at,expires_at,created_at,updated_at) VALUES(?,?,'trial','active',?,?,?,?)`, licenseID, "", nowRaw, expRaw, nowRaw, nowRaw); err != nil {
		return licenseRow{}, err
	}
	if _, err := tx.Exec(`INSERT INTO trials(host_id,license_id,trial_started_at,trial_expires_at,created_at) VALUES(?,?,?,?,?)`, req.HostID, licenseID, nowRaw, expRaw, nowRaw); err != nil {
		return licenseRow{}, err
	}
	if err := auditTx(tx, licenseID, "trial_created", "server", "first accepted host activation", map[string]any{"host_id": req.HostID, "expires_at": expRaw}, now); err != nil {
		return licenseRow{}, err
	}
	return licenseRow{LicenseID: licenseID, Plan: "trial", Status: "active", StartsAt: now, ExpiresAt: expires}, nil
}

func (s *Server) activateCodeTx(tx *sql.Tx, req licensing.ActivationRequest, code string, now time.Time) (licenseRow, bool, string, error) {
	hash := activationCodeHash(code)
	var customerID, plan, usedAt, existingLicense, purpose, targetLicenseID, reason string
	var termCount int
	err := tx.QueryRow(`SELECT customer_id,plan,term_count,used_at,license_id,purpose,target_license_id,reason FROM activation_codes WHERE code_hash=?`, hash).Scan(&customerID, &plan, &termCount, &usedAt, &existingLicense, &purpose, &targetLicenseID, &reason)
	if errors.Is(err, sql.ErrNoRows) {
		return licenseRow{}, false, "", errors.New("invalid_activation_code")
	}
	if err != nil {
		return licenseRow{}, false, "", err
	}
	if strings.TrimSpace(usedAt) != "" {
		return licenseRow{}, false, "", errors.New("activation_code_already_used")
	}
	if purpose == "rebind" {
		lic, err := loadLicenseTx(tx, targetLicenseID)
		if err != nil {
			return licenseRow{}, false, "", err
		}
		if lic.Status != "active" || !now.Before(lic.ExpiresAt) {
			return licenseRow{}, false, "", errors.New("rebind_target_not_active")
		}
		res, err := tx.Exec(`UPDATE activation_codes SET used_at=?, license_id=? WHERE code_hash=? AND used_at=''`, now.Format(time.RFC3339Nano), lic.LicenseID, hash)
		if err != nil {
			return licenseRow{}, false, "", err
		}
		if n, _ := res.RowsAffected(); n != 1 {
			return licenseRow{}, false, "", errors.New("activation_code_already_used")
		}
		if err := auditTx(tx, lic.LicenseID, "rebind_code_redeemed", "client", reason, map[string]any{"new_host_id": req.HostID, "new_install_id": req.InstallID}, now); err != nil {
			return licenseRow{}, false, "", err
		}
		return lic, true, reason, nil
	}
	if termCount < 1 {
		termCount = 1
	}
	licenseID, err := newLicenseID("PAID")
	if err != nil {
		return licenseRow{}, false, "", err
	}
	expires := addPlan(now, plan, termCount)
	nowRaw, expRaw := now.Format(time.RFC3339Nano), expires.Format(time.RFC3339Nano)
	if _, err := tx.Exec(`INSERT INTO licenses(license_id,customer_id,plan,status,starts_at,expires_at,created_at,updated_at) VALUES(?,?,?,'active',?,?,?,?)`, licenseID, customerID, plan, nowRaw, expRaw, nowRaw, nowRaw); err != nil {
		return licenseRow{}, false, "", err
	}
	// Converting a host from trial to paid preserves the trial history but makes
	// the paid entitlement authoritative for future reinstall/reconciliation.
	if _, err := tx.Exec(`UPDATE licenses SET status='suspended',updated_at=? WHERE license_id IN (SELECT license_id FROM trials WHERE host_id=?) AND plan='trial' AND status='active'`, nowRaw, req.HostID); err != nil {
		return licenseRow{}, false, "", err
	}
	if _, err := tx.Exec(`UPDATE host_bindings SET active=0,rebind_reason='converted to paid entitlement' WHERE license_id IN (SELECT license_id FROM trials WHERE host_id=?) AND active=1`, req.HostID); err != nil {
		return licenseRow{}, false, "", err
	}
	res, err := tx.Exec(`UPDATE activation_codes SET used_at=?, license_id=? WHERE code_hash=? AND used_at=''`, nowRaw, licenseID, hash)
	if err != nil {
		return licenseRow{}, false, "", err
	}
	if n, _ := res.RowsAffected(); n != 1 {
		return licenseRow{}, false, "", errors.New("activation_code_already_used")
	}
	if err := auditTx(tx, licenseID, "paid_activation_created", "server", "activation code redeemed", map[string]any{"customer_id": customerID, "plan": plan, "terms": termCount, "host_id": req.HostID}, now); err != nil {
		return licenseRow{}, false, "", err
	}
	return licenseRow{LicenseID: licenseID, CustomerID: customerID, Plan: plan, Status: "active", StartsAt: now, ExpiresAt: expires}, false, "", nil
}

func (s *Server) bindRequestTx(tx *sql.Tx, licenseID string, req licensing.ActivationRequest, now time.Time, allowHostMove bool, rebindReason string) error {
	var activeID int64
	var activeHost, activeDevice, activeInstall, activeFingerprintJSON string
	err := tx.QueryRow(`SELECT id,host_id,device_public_key,install_id,fingerprint_json FROM host_bindings WHERE license_id=? AND active=1`, licenseID).Scan(&activeID, &activeHost, &activeDevice, &activeInstall, &activeFingerprintJSON)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	fpJSON, _ := json.Marshal(req.Fingerprint)
	nowRaw := now.Format(time.RFC3339Nano)
	if err == nil {
		if activeHost != req.HostID && !allowHostMove {
			return errors.New("license_bound_to_different_host")
		}
		if activeDevice == req.DevicePublicKey && activeInstall == req.InstallID {
			_, err = tx.Exec(`UPDATE host_bindings SET last_seen_at=?,client_version=?,fingerprint_version=?,fingerprint_json=? WHERE id=?`, nowRaw, req.Version, req.FingerprintVer, string(fpJSON), activeID)
			return err
		}
		// A matching HostID alone is not sufficient to auto-rebind a fresh
		// installation because SMBIOS UUIDs can be cloned/spoofed. Require at
		// least one independent hardware component to match the previously
		// accepted fingerprint. An explicit one-time JMS rebind code is the
		// audited recovery path when the motherboard identity really changed.
		if activeHost == req.HostID && !allowHostMove {
			var oldFingerprint map[string]string
			if err := json.Unmarshal([]byte(activeFingerprintJSON), &oldFingerprint); err != nil || !fingerprintsCorroborate(oldFingerprint, req.Fingerprint) {
				return errors.New("same_host_reinstall_requires_rebind")
			}
		}
		reason := "same-host reinstall"
		action := "same_host_reinstall_rebind"
		auditReason := "same host id with new installation key"
		if activeHost != req.HostID {
			reason = strings.TrimSpace(rebindReason)
			if reason == "" {
				reason = "explicit JMS rebind"
			}
			action = "rebind"
			auditReason = reason
		}
		if _, err := tx.Exec(`UPDATE host_bindings SET active=0,rebind_reason=? WHERE id=?`, reason, activeID); err != nil {
			return err
		}
		if err := auditTx(tx, licenseID, action, "server", auditReason, map[string]any{"old_host_id": activeHost, "new_host_id": req.HostID, "old_install_id": activeInstall, "new_install_id": req.InstallID}, now); err != nil {
			return err
		}
	}
	_, err = tx.Exec(`INSERT INTO host_bindings(license_id,host_id,fingerprint_version,fingerprint_json,device_public_key,install_id,first_activated_at,last_seen_at,client_version,active,rebind_reason) VALUES(?,?,?,?,?,?,?,?,?,1,'')`, licenseID, req.HostID, req.FingerprintVer, string(fpJSON), req.DevicePublicKey, req.InstallID, nowRaw, nowRaw, req.Version)
	if err != nil {
		return err
	}
	if allowHostMove {
		// If the entitlement being moved is a trial, the replacement host must
		// inherit the original trial-consumed history. This prevents a chain of
		// legitimate rebinds from accidentally creating fresh trials later.
		if _, err := tx.Exec(`INSERT OR IGNORE INTO trials(host_id,license_id,trial_started_at,trial_expires_at,created_at)
			SELECT ?,license_id,trial_started_at,trial_expires_at,? FROM trials WHERE license_id=? ORDER BY created_at LIMIT 1`, req.HostID, nowRaw, licenseID); err != nil {
			return err
		}
	}
	return nil
}

func fingerprintsCorroborate(oldFP, newFP map[string]string) bool {
	for _, key := range []string{"baseboard_serial", "bios_serial", "disk_serials"} {
		a := strings.TrimSpace(oldFP[key])
		b := strings.TrimSpace(newFP[key])
		if a != "" && b != "" && a == b {
			return true
		}
	}
	return false
}

func (s *Server) signToken(lic licenseRow, hostID, deviceKey string, now time.Time) (string, error) {
	leaseExpiry := now.Add(s.leaseDuration)
	if lic.ExpiresAt.Before(leaseExpiry) {
		leaseExpiry = lic.ExpiresAt
	}
	claims := licensing.Claims{
		Version: 1, Product: s.product, LicenseID: lic.LicenseID, Plan: lic.Plan, Trial: lic.Plan == "trial",
		HostID: hostID, DevicePublicKey: deviceKey,
		IssuedAt: now.Format(time.RFC3339Nano), NotBefore: now.Format(time.RFC3339Nano),
		LicenseExpiresAt: lic.ExpiresAt.UTC().Format(time.RFC3339Nano), LeaseExpiresAt: leaseExpiry.UTC().Format(time.RFC3339Nano), Features: []string{"core"},
	}
	payload, err := json.Marshal(claims)
	if err != nil {
		return "", err
	}
	return licensing.EncodeEnvelope(payload, s.signingKey)
}

func (s *Server) validateActivationRequest(req licensing.ActivationRequest, now time.Time) error {
	if req.Product != s.product || strings.TrimSpace(req.HostID) == "" || strings.TrimSpace(req.InstallID) == "" || strings.TrimSpace(req.DevicePublicKey) == "" || strings.TrimSpace(req.Nonce) == "" || strings.TrimSpace(req.Proof) == "" {
		return errors.New("invalid_activation_request")
	}
	if len(req.ActivationCode) > 256 || len(req.Version) > 128 || len(req.HostID) > 256 || len(req.InstallID) > 128 || len(req.Nonce) > 256 || len(req.Proof) > 512 {
		return errors.New("request_field_too_long")
	}
	pub, err := parseDevicePublicKey(req.DevicePublicKey)
	if err != nil {
		return err
	}
	if err := validateTimestamp(req.Timestamp, now, s.requestSkew); err != nil {
		return err
	}
	msg := strings.Join([]string{req.Product, req.HostID, req.InstallID, req.DevicePublicKey, req.Timestamp, req.Nonce}, "\n")
	return verifyProof(pub, req.Proof, msg)
}

func (s *Server) validateRefreshRequest(req licensing.RefreshRequest, now time.Time) error {
	if req.Product != s.product || strings.TrimSpace(req.HostID) == "" || strings.TrimSpace(req.LicenseID) == "" || strings.TrimSpace(req.DevicePublicKey) == "" || strings.TrimSpace(req.Nonce) == "" || strings.TrimSpace(req.Proof) == "" {
		return errors.New("invalid_refresh_request")
	}
	if len(req.Version) > 128 || len(req.HostID) > 256 || len(req.LicenseID) > 128 || len(req.Nonce) > 256 || len(req.Proof) > 512 {
		return errors.New("request_field_too_long")
	}
	pub, err := parseDevicePublicKey(req.DevicePublicKey)
	if err != nil {
		return err
	}
	if err := validateTimestamp(req.Timestamp, now, s.requestSkew); err != nil {
		return err
	}
	msg := strings.Join([]string{req.Product, req.HostID, req.LicenseID, req.DevicePublicKey, req.Timestamp, req.Nonce}, "\n")
	return verifyProof(pub, req.Proof, msg)
}

func validateTimestamp(raw string, now time.Time, skew time.Duration) error {
	t, err := time.Parse(time.RFC3339Nano, strings.TrimSpace(raw))
	if err != nil {
		return errors.New("invalid_request_timestamp")
	}
	d := now.Sub(t.UTC())
	if d < 0 {
		d = -d
	}
	if d > skew {
		return errors.New("stale_request_timestamp")
	}
	return nil
}

func parseDevicePublicKey(raw string) (ed25519.PublicKey, error) {
	b, err := rawB64.DecodeString(strings.TrimSpace(raw))
	if err != nil || len(b) != ed25519.PublicKeySize {
		return nil, errors.New("invalid_device_public_key")
	}
	return ed25519.PublicKey(b), nil
}

func verifyProof(pub ed25519.PublicKey, rawProof, msg string) error {
	sig, err := rawB64.DecodeString(strings.TrimSpace(rawProof))
	if err != nil || len(sig) != ed25519.SignatureSize || !ed25519.Verify(pub, []byte(msg), sig) {
		return errors.New("invalid_device_proof")
	}
	return nil
}

func consumeNonce(tx *sql.Tx, deviceKey, nonce string, now time.Time) error {
	if len(strings.TrimSpace(nonce)) < 16 {
		return errors.New("invalid_nonce")
	}
	_, err := tx.Exec(`INSERT INTO replay_nonces(device_public_key,nonce,seen_at) VALUES(?,?,?)`, deviceKey, nonce, now.UTC().Format(time.RFC3339Nano))
	if err != nil {
		if strings.Contains(strings.ToLower(err.Error()), "unique") || strings.Contains(strings.ToLower(err.Error()), "constraint") {
			return errors.New("replayed_request")
		}
		return err
	}
	return nil
}

func loadLicenseTx(tx *sql.Tx, licenseID string) (licenseRow, error) {
	var l licenseRow
	var startsRaw, expiresRaw string
	err := tx.QueryRow(`SELECT license_id,customer_id,plan,status,starts_at,expires_at FROM licenses WHERE license_id=?`, licenseID).Scan(&l.LicenseID, &l.CustomerID, &l.Plan, &l.Status, &startsRaw, &expiresRaw)
	if errors.Is(err, sql.ErrNoRows) {
		return l, errors.New("license_not_found")
	}
	if err != nil {
		return l, err
	}
	l.StartsAt, err = time.Parse(time.RFC3339Nano, startsRaw)
	if err != nil {
		return l, err
	}
	l.ExpiresAt, err = time.Parse(time.RFC3339Nano, expiresRaw)
	return l, err
}

func (s *Server) CreateActivationCode(ctx context.Context, customerID, plan string, terms int, actor string) (string, error) {
	plan = strings.ToLower(strings.TrimSpace(plan))
	if plan != "monthly" && plan != "annual" {
		return "", errors.New("plan must be monthly or annual")
	}
	if terms < 1 || terms > 120 {
		return "", errors.New("term count out of range")
	}
	raw := make([]byte, 18)
	if _, err := rand.Read(raw); err != nil {
		return "", err
	}
	code := "CX-" + strings.ToUpper(base64.RawURLEncoding.EncodeToString(raw))
	now := s.now().UTC()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return "", err
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`INSERT INTO activation_codes(code_hash,customer_id,plan,term_count,created_at) VALUES(?,?,?,?,?)`, activationCodeHash(code), strings.TrimSpace(customerID), plan, terms, now.Format(time.RFC3339Nano)); err != nil {
		return "", err
	}
	if err := auditTx(tx, "", "activation_code_created", actor, "", map[string]any{"customer_id": customerID, "plan": plan, "terms": terms}, now); err != nil {
		return "", err
	}
	if err := tx.Commit(); err != nil {
		return "", err
	}
	return code, nil
}

func (s *Server) CreateRebindCode(ctx context.Context, licenseID, actor, reason string) (string, error) {
	if strings.TrimSpace(reason) == "" {
		return "", errors.New("rebind reason is required")
	}
	lic, err := s.GetLicense(ctx, licenseID)
	if err != nil {
		return "", err
	}
	if lic.Status != "active" {
		return "", errors.New("rebind target is not active")
	}
	expiresAt, err := time.Parse(time.RFC3339Nano, lic.ExpiresAt)
	if err != nil || !s.now().UTC().Before(expiresAt) {
		return "", errors.New("rebind target is expired")
	}
	raw := make([]byte, 18)
	if _, err := rand.Read(raw); err != nil {
		return "", err
	}
	code := "CX-RB-" + strings.ToUpper(base64.RawURLEncoding.EncodeToString(raw))
	now := s.now().UTC()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return "", err
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`INSERT INTO activation_codes(code_hash,customer_id,plan,term_count,created_at,purpose,target_license_id,reason) VALUES(?,?,?,?,?,'rebind',?,?)`, activationCodeHash(code), lic.CustomerID, lic.Plan, 1, now.Format(time.RFC3339Nano), licenseID, reason); err != nil {
		return "", err
	}
	if err := auditTx(tx, licenseID, "rebind_code_created", actor, reason, nil, now); err != nil {
		return "", err
	}
	if err := tx.Commit(); err != nil {
		return "", err
	}
	return code, nil
}

func (s *Server) RenewLicense(ctx context.Context, licenseID, plan string, terms int, actor, reason string) (License, error) {
	plan = strings.ToLower(strings.TrimSpace(plan))
	if plan != "monthly" && plan != "annual" {
		return License{}, errors.New("plan must be monthly or annual")
	}
	if terms < 1 || terms > 120 {
		return License{}, errors.New("term count out of range")
	}
	now := s.now().UTC()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return License{}, err
	}
	defer tx.Rollback()
	lic, err := loadLicenseTx(tx, licenseID)
	if err != nil {
		return License{}, err
	}
	if lic.Status == "revoked" {
		return License{}, errors.New("license_revoked")
	}
	base := lic.ExpiresAt
	if now.After(base) {
		base = now
	}
	expires := addPlan(base, plan, terms)
	if _, err := tx.Exec(`UPDATE licenses SET plan=?,status='active',expires_at=?,updated_at=? WHERE license_id=?`, plan, expires.Format(time.RFC3339Nano), now.Format(time.RFC3339Nano), licenseID); err != nil {
		return License{}, err
	}
	if err := auditTx(tx, licenseID, "renewal", actor, reason, map[string]any{"plan": plan, "terms": terms, "previous_expiry": lic.ExpiresAt.Format(time.RFC3339Nano), "new_expiry": expires.Format(time.RFC3339Nano)}, now); err != nil {
		return License{}, err
	}
	if err := tx.Commit(); err != nil {
		return License{}, err
	}
	return s.GetLicense(ctx, licenseID)
}

func (s *Server) SetLicenseStatus(ctx context.Context, licenseID, status, actor, reason string) (License, error) {
	status = strings.ToLower(strings.TrimSpace(status))
	if status != "active" && status != "suspended" && status != "revoked" {
		return License{}, errors.New("invalid license status")
	}
	now := s.now().UTC()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return License{}, err
	}
	defer tx.Rollback()
	current, err := loadLicenseTx(tx, licenseID)
	if err != nil {
		return License{}, err
	}
	if current.Status == "revoked" && status != "revoked" {
		return License{}, errors.New("revoked_license_is_terminal")
	}
	res, err := tx.Exec(`UPDATE licenses SET status=?,updated_at=? WHERE license_id=?`, status, now.Format(time.RFC3339Nano), licenseID)
	if err != nil {
		return License{}, err
	}
	if n, _ := res.RowsAffected(); n != 1 {
		return License{}, errors.New("license_not_found")
	}
	if err := auditTx(tx, licenseID, status, actor, reason, nil, now); err != nil {
		return License{}, err
	}
	if err := tx.Commit(); err != nil {
		return License{}, err
	}
	return s.GetLicense(ctx, licenseID)
}

func (s *Server) RebindLicense(ctx context.Context, licenseID, hostID, deviceKey, installID, actor, reason string) error {
	if strings.TrimSpace(reason) == "" {
		return errors.New("rebind reason is required")
	}
	if _, err := parseDevicePublicKey(deviceKey); err != nil {
		return err
	}
	if strings.TrimSpace(hostID) == "" || strings.TrimSpace(installID) == "" {
		return errors.New("host and install id are required")
	}
	now := s.now().UTC()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	lic, err := loadLicenseTx(tx, licenseID)
	if err != nil {
		return err
	}
	if lic.Status != "active" {
		return fmt.Errorf("license_%s", lic.Status)
	}
	if !now.Before(lic.ExpiresAt) {
		return errors.New("license_expired")
	}
	if _, err := tx.Exec(`UPDATE host_bindings SET active=0,rebind_reason=? WHERE license_id=? AND active=1`, reason, licenseID); err != nil {
		return err
	}
	nowRaw := now.Format(time.RFC3339Nano)
	if _, err := tx.Exec(`INSERT INTO host_bindings(license_id,host_id,fingerprint_version,fingerprint_json,device_public_key,install_id,first_activated_at,last_seen_at,client_version,active,rebind_reason) VALUES(?,?,0,'{}',?,?,?,?, '',1,?)`, licenseID, hostID, deviceKey, installID, nowRaw, nowRaw, reason); err != nil {
		return err
	}
	if _, err := tx.Exec(`INSERT OR IGNORE INTO trials(host_id,license_id,trial_started_at,trial_expires_at,created_at)
		SELECT ?,license_id,trial_started_at,trial_expires_at,? FROM trials WHERE license_id=? ORDER BY created_at LIMIT 1`, hostID, nowRaw, licenseID); err != nil {
		return err
	}
	if err := auditTx(tx, licenseID, "rebind", actor, reason, map[string]any{"host_id": hostID, "install_id": installID}, now); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Server) GetLicense(ctx context.Context, licenseID string) (License, error) {
	var out License
	err := s.db.QueryRowContext(ctx, `SELECT l.license_id,l.customer_id,l.plan,l.status,l.starts_at,l.expires_at,COALESCE(b.host_id,''),COALESCE(b.last_seen_at,'') FROM licenses l LEFT JOIN host_bindings b ON b.license_id=l.license_id AND b.active=1 WHERE l.license_id=?`, licenseID).Scan(&out.LicenseID, &out.CustomerID, &out.Plan, &out.Status, &out.StartsAt, &out.ExpiresAt, &out.HostID, &out.LastSeenAt)
	if errors.Is(err, sql.ErrNoRows) {
		return out, errors.New("license_not_found")
	}
	return out, err
}

func (s *Server) ListLicenses(ctx context.Context) ([]License, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT l.license_id,l.customer_id,l.plan,l.status,l.starts_at,l.expires_at,COALESCE(b.host_id,''),COALESCE(b.last_seen_at,'') FROM licenses l LEFT JOIN host_bindings b ON b.license_id=l.license_id AND b.active=1 ORDER BY l.created_at DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []License
	for rows.Next() {
		var x License
		if err := rows.Scan(&x.LicenseID, &x.CustomerID, &x.Plan, &x.Status, &x.StartsAt, &x.ExpiresAt, &x.HostID, &x.LastSeenAt); err != nil {
			return nil, err
		}
		out = append(out, x)
	}
	return out, rows.Err()
}

func (s *Server) ListAudit(ctx context.Context, limit int) ([]AuditEvent, error) {
	if limit <= 0 || limit > 1000 {
		limit = 100
	}
	rows, err := s.db.QueryContext(ctx, `SELECT id,license_id,action,actor,reason,meta_json,created_at FROM license_audit ORDER BY id DESC LIMIT ?`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []AuditEvent
	for rows.Next() {
		var x AuditEvent
		if err := rows.Scan(&x.ID, &x.LicenseID, &x.Action, &x.Actor, &x.Reason, &x.MetaJSON, &x.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, x)
	}
	return out, rows.Err()
}

func auditTx(tx *sql.Tx, licenseID, action, actor, reason string, meta any, now time.Time) error {
	metaJSON := "{}"
	if meta != nil {
		if b, err := json.Marshal(meta); err == nil {
			metaJSON = string(b)
		}
	}
	_, err := tx.Exec(`INSERT INTO license_audit(license_id,action,actor,reason,meta_json,created_at) VALUES(?,?,?,?,?,?)`, licenseID, action, actor, reason, metaJSON, now.UTC().Format(time.RFC3339Nano))
	return err
}

func activationCodeHash(code string) string {
	sum := sha256.Sum256([]byte(strings.ToUpper(strings.TrimSpace(code))))
	return hex.EncodeToString(sum[:])
}

func newLicenseID(kind string) (string, error) {
	b := make([]byte, 9)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return "JMS-CX-" + kind + "-" + strings.ToUpper(hex.EncodeToString(b)), nil
}

func addPlan(base time.Time, plan string, terms int) time.Time {
	if plan == "annual" {
		return addCalendarYearsClamp(base, terms)
	}
	return addCalendarMonthsClamp(base, terms)
}

func addCalendarMonthsClamp(t time.Time, months int) time.Time {
	y, m, d := t.Date()
	hour, min, sec := t.Clock()
	nsec := t.Nanosecond()
	total := int(m) - 1 + months
	y += total / 12
	total %= 12
	if total < 0 {
		total += 12
		y--
	}
	m = time.Month(total + 1)
	last := time.Date(y, m+1, 0, hour, min, sec, nsec, t.Location()).Day()
	if d > last {
		d = last
	}
	return time.Date(y, m, d, hour, min, sec, nsec, t.Location())
}

func addCalendarYearsClamp(t time.Time, years int) time.Time {
	y, m, d := t.Date()
	hour, min, sec := t.Clock()
	nsec := t.Nanosecond()
	y += years
	last := time.Date(y, m+1, 0, hour, min, sec, nsec, t.Location()).Day()
	if d > last {
		d = last
	}
	return time.Date(y, m, d, hour, min, sec, nsec, t.Location())
}

func decodeStrictJSON(w http.ResponseWriter, r *http.Request, dst any) error {
	r.Body = http.MaxBytesReader(w, r.Body, 64<<10)
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		return err
	}
	var extra any
	if err := dec.Decode(&extra); err != io.EOF {
		if err == nil {
			return errors.New("multiple JSON values")
		}
		return err
	}
	return nil
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeLicenseError(w http.ResponseWriter, err error) {
	msg := strings.TrimSpace(err.Error())
	status, publicMsg, known := classifyLicenseError(msg)
	if !known {
		log.Printf("license server internal error: %v", err)
		writeJSON(w, http.StatusInternalServerError, map[string]any{"ok": false, "error": "license_service_error"})
		return
	}
	writeJSON(w, status, map[string]any{"ok": false, "error": publicMsg})
}

func classifyLicenseError(msg string) (int, string, bool) {
	knownPrefixes := []string{
		"invalid_", "request_field_too_long", "stale_request_timestamp", "replayed_request",
		"activation_code_", "license_", "trial_already_used", "rebind_",
		"same_host_reinstall_requires_rebind",
	}
	known := false
	for _, p := range knownPrefixes {
		if strings.HasPrefix(msg, p) {
			known = true
			break
		}
	}
	if !known {
		return http.StatusInternalServerError, "license_service_error", false
	}
	status := http.StatusBadRequest
	switch {
	case strings.Contains(msg, "suspended"), strings.Contains(msg, "revoked"), strings.Contains(msg, "expired"), strings.Contains(msg, "trial_already_used"), strings.Contains(msg, "binding_mismatch"), strings.Contains(msg, "different_host"), strings.Contains(msg, "requires_rebind"):
		status = http.StatusForbidden
	case strings.Contains(msg, "not_found"):
		status = http.StatusNotFound
	case strings.Contains(msg, "replayed"), strings.Contains(msg, "already_used"):
		status = http.StatusConflict
	}
	return status, msg, true
}

func clientIP(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		host = strings.TrimSpace(r.RemoteAddr)
	}
	peer := net.ParseIP(host)
	// The recommended deployment binds the application to loopback behind a
	// local HTTPS reverse proxy. Trust forwarding headers only from loopback;
	// direct/non-loopback clients cannot spoof their rate-limit identity.
	if peer != nil && peer.IsLoopback() {
		if xff := strings.TrimSpace(strings.Split(r.Header.Get("X-Forwarded-For"), ",")[0]); net.ParseIP(xff) != nil {
			return xff
		}
		if xr := strings.TrimSpace(r.Header.Get("X-Real-IP")); net.ParseIP(xr) != nil {
			return xr
		}
	}
	return host
}

const maxRateLimiterKeys = 8192

type rateLimiter struct {
	mu    sync.Mutex
	m     map[string]rateWindow
	calls uint64
}

type rateWindow struct {
	start   time.Time
	expires time.Time
	count   int
}

func newRateLimiter() *rateLimiter { return &rateLimiter{m: map[string]rateWindow{}} }
func (r *rateLimiter) Allow(ip, action string, limit int, window time.Duration, now time.Time) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.calls++
	if r.calls%256 == 0 || len(r.m) >= maxRateLimiterKeys {
		for k, v := range r.m {
			if !v.expires.After(now) {
				delete(r.m, k)
			}
		}
	}
	key := ip + "|" + action
	cur, exists := r.m[key]
	if !exists && len(r.m) >= maxRateLimiterKeys {
		// Fail closed for previously unseen scanner sources rather than allowing
		// unbounded memory growth under a high-cardinality source-IP attack.
		return false
	}
	if !exists || cur.start.IsZero() || !cur.expires.After(now) {
		r.m[key] = rateWindow{start: now, expires: now.Add(window), count: 1}
		return true
	}
	if cur.count >= limit {
		return false
	}
	cur.count++
	r.m[key] = cur
	return true
}
