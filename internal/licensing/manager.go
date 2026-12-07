package licensing

import (
	"context"
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

type Manager struct {
	mu             sync.Mutex
	issuerMu       sync.Mutex
	cfg            Config
	licenseDir     string
	tokenPath      string
	statePath      string
	fingerprint    Fingerprint
	identity       deviceIdentity
	vendorKey      ed25519.PublicKey
	claims         Claims
	token          string
	local          localState
	stateExists    bool
	stateErr       error
	lastRefreshErr string
	httpClient     *http.Client
}

func ConfigFromEnv(dataDir, version string) Config {
	serverURL := strings.TrimSpace(EmbeddedLicenseServerURL)
	publicKey := strings.TrimSpace(EmbeddedVendorPublicKey)
	productionEnforcement := parseBoolValue(EmbeddedEnforcement)
	enforce := productionEnforcement

	// Environment configuration exists only for an explicitly enabled lab/dev
	// build. Once production enforcement is embedded in the executable, all
	// licensing environment overrides are ignored, including the dev switch.
	if !productionEnforcement && envBool("COREX_LICENSE_ALLOW_DEV_CONFIG") {
		if v := strings.TrimSpace(os.Getenv("COREX_LICENSE_SERVER_URL")); v != "" {
			serverURL = v
		}
		if v := strings.TrimSpace(os.Getenv("COREX_LICENSE_PUBLIC_KEY")); v != "" {
			publicKey = v
		}
		enforce = envBool("COREX_LICENSE_ENFORCE")
	}

	return Config{
		DataDir:       dataDir,
		ServerURL:     serverURL,
		PublicKeyB64:  publicKey,
		Enforce:       enforce,
		Product:       ProductID,
		Version:       version,
		RefreshPeriod: DefaultRefresh,
	}
}

func parseBoolValue(raw string) bool {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "1", "true", "yes", "on":
		return true
	default:
		return false
	}
}

func envBool(key string) bool {
	switch strings.ToLower(strings.TrimSpace(os.Getenv(key))) {
	case "1", "true", "yes", "on":
		return true
	default:
		return false
	}
}

func NewManager(cfg Config) (*Manager, error) {
	if strings.TrimSpace(cfg.DataDir) == "" {
		return nil, errors.New("license data directory is required")
	}
	if cfg.Product == "" {
		cfg.Product = ProductID
	}
	if cfg.RefreshPeriod <= 0 {
		cfg.RefreshPeriod = DefaultRefresh
	}
	licenseDir := filepath.Join(cfg.DataDir, "licensing")
	id, err := loadOrCreateIdentity(licenseDir)
	if err != nil {
		return nil, fmt.Errorf("device identity: %w", err)
	}
	facts, err := collectHostFacts()
	if err != nil {
		return nil, fmt.Errorf("host fingerprint: %w", err)
	}
	fp, err := BuildFingerprint(facts)
	if err != nil {
		return nil, fmt.Errorf("host fingerprint: %w", err)
	}
	m := &Manager{
		cfg: cfg, licenseDir: licenseDir,
		tokenPath:   filepath.Join(licenseDir, "license.token"),
		statePath:   filepath.Join(licenseDir, "state.signed.json"),
		fingerprint: fp, identity: id,
		httpClient: &http.Client{Timeout: 12 * time.Second},
	}
	if cfg.PublicKeyB64 != "" {
		m.vendorKey, err = parseVendorPublicKey(cfg.PublicKeyB64)
		if err != nil {
			if cfg.Enforce {
				return nil, err
			}
			m.lastRefreshErr = err.Error()
		}
	}
	m.local, m.stateExists, m.stateErr = loadLocalState(m.statePath, id.PublicKey)
	m.lastRefreshErr = m.local.LastError
	_ = m.loadTokenLocked()
	if m.token != "" && m.stateExists && m.stateErr == nil {
		if _, e := parseRFC3339(m.local.LastTrustedServerUTC); e != nil {
			m.stateErr = errors.New("trusted server time is missing from local license state")
		}
	}
	if m.local.RegistryBound && m.stateErr == nil {
		if reg, ok, regErr := readRegistryMirror("InstallId", "HostId"); regErr != nil {
			m.stateErr = regErr
		} else if !ok || reg["InstallId"] != id.InstallID || reg["HostId"] != fp.HostID {
			m.stateErr = errors.New("Windows license registry mirror is missing or does not match this host")
		}
	}
	m.observeClockLocked(time.Now().UTC())
	return m, nil
}

func (m *Manager) HostID() string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.fingerprint.HostID
}

func (m *Manager) loadTokenLocked() error {
	b, err := os.ReadFile(m.tokenPath)
	if os.IsNotExist(err) {
		m.token = ""
		m.claims = Claims{}
		return nil
	}
	if err != nil {
		return err
	}
	token := strings.TrimSpace(string(b))
	if len(m.vendorKey) != ed25519.PublicKeySize {
		m.token = token
		return nil
	}
	claims, err := VerifyToken(token, m.vendorKey)
	if err != nil {
		m.token = token
		m.claims = Claims{}
		return err
	}
	m.token = token
	m.claims = claims
	return nil
}

func (m *Manager) storeVerifiedTokenLocked(token string) error {
	if len(m.vendorKey) != ed25519.PublicKeySize {
		return errors.New("license verification key is not configured")
	}
	claims, err := VerifyToken(token, m.vendorKey)
	if err != nil {
		return err
	}
	if !strings.EqualFold(claims.Product, m.cfg.Product) {
		return errors.New("license is for a different product")
	}
	if claims.HostID != m.fingerprint.HostID {
		return errors.New("license host does not match this computer")
	}
	if claims.DevicePublicKey != rawB64.EncodeToString(m.identity.PublicKey) {
		return errors.New("license device key does not match this installation")
	}
	issued, _ := parseRFC3339(claims.IssuedAt)
	lease, _ := parseRFC3339(claims.LeaseExpiresAt)
	licenseExpiry, _ := parseRFC3339(claims.LicenseExpiresAt)
	if lease.Before(issued) {
		return errors.New("license server issued a lease before issued_at")
	}
	if lease.Sub(issued) > OfflineLimit+15*time.Minute {
		return errors.New("license server issued an offline lease longer than policy")
	}
	if lease.After(licenseExpiry) {
		return errors.New("license server issued a lease beyond entitlement expiry")
	}
	// Trusted server time must be monotonic. A successfully verified online
	// response is also the authority that repairs a local wall-clock high-water
	// mark after an accidental/hostile forward jump followed by correction.
	if prev, err := parseRFC3339(m.local.LastTrustedServerUTC); err == nil && issued.Add(ClockRollbackSkew).Before(prev) {
		return errors.New("license server trusted time moved backwards")
	}
	if err := os.WriteFile(m.tokenPath+".tmp", []byte(token+"\n"), 0o600); err != nil {
		return err
	}
	if err := os.Rename(m.tokenPath+".tmp", m.tokenPath); err != nil {
		_ = os.Remove(m.tokenPath + ".tmp")
		return err
	}
	m.token = token
	m.claims = claims
	m.local.LastTrustedServerUTC = issued.UTC().Format(time.RFC3339Nano)
	// Online verification is the trusted clock recovery point. Do not preserve a
	// stale future local high-water mark after the license server has proved the
	// current trusted time with a valid signed token.
	m.local.MaxObservedUTC = issued.UTC().Format(time.RFC3339Nano)
	m.local.LastError = ""
	m.local.IssuerDenial = ""
	m.lastRefreshErr = ""
	m.stateErr = nil
	if err := writeRegistryMirror(map[string]string{
		"InstallId":       m.identity.InstallID,
		"HostId":          m.fingerprint.HostID,
		"LicenseId":       claims.LicenseID,
		"Plan":            claims.Plan,
		"LeaseExpiresUtc": claims.LeaseExpiresAt,
	}); err == nil {
		m.local.RegistryBound = true
	}
	if err := saveLocalState(m.statePath, m.local, m.identity.PrivateKey); err != nil {
		m.stateErr = err
		return err
	}
	m.stateExists = true
	return nil
}

func (m *Manager) observeClockLocked(now time.Time) {
	if now.IsZero() || m.stateErr != nil || (m.token != "" && !m.stateExists) {
		return
	}
	prev, err := parseRFC3339(m.local.MaxObservedUTC)
	// Status is polled frequently by the UI. Persist the trusted clock high-water
	// mark at a bounded cadence rather than writing the state file every minute.
	if err != nil || now.Sub(prev) >= ClockCheckpoint {
		m.local.MaxObservedUTC = now.UTC().Format(time.RFC3339Nano)
		if err := saveLocalState(m.statePath, m.local, m.identity.PrivateKey); err == nil {
			m.stateExists = true
		}
	}
}

func (m *Manager) clockRolledBackLocked(now time.Time) bool {
	for _, raw := range []string{m.local.LastTrustedServerUTC, m.local.MaxObservedUTC} {
		if t, err := parseRFC3339(raw); err == nil && now.Add(ClockRollbackSkew).Before(t) {
			return true
		}
	}
	return false
}

func (m *Manager) Status(now time.Time) Status {
	m.mu.Lock()
	defer m.mu.Unlock()
	if now.IsZero() {
		now = time.Now().UTC()
	}
	now = now.UTC()
	m.observeClockLocked(now)
	st := Status{
		EnforcementEnabled: m.cfg.Enforce,
		HostID:             m.fingerprint.HostID,
		FingerprintVersion: m.fingerprint.Version,
		ServerConfigured:   strings.TrimSpace(m.cfg.ServerURL) != "" && len(m.vendorKey) == ed25519.PublicKeySize,
		LastError:          m.lastRefreshErr,
	}
	if !m.cfg.Enforce {
		st.State, st.CanExecute = "DEVELOPMENT_BYPASS", true
		st.Reason = "license enforcement is disabled"
		return st
	}
	if !st.ServerConfigured {
		st.State = "LICENSE_CONFIGURATION_ERROR"
		st.Reason = "license server or verification key is not configured"
		return st
	}
	if m.stateErr != nil {
		st.State = "STATE_TAMPERED"
		st.Reason = "local license state failed integrity verification"
		return st
	}
	if m.local.IssuerDenial != "" {
		st.State = m.local.IssuerDenial
		st.LicenseID, st.Plan, st.Trial = m.claims.LicenseID, m.claims.Plan, m.claims.Trial
		st.LicenseExpiresAt, st.LeaseExpiresAt = m.claims.LicenseExpiresAt, m.claims.LeaseExpiresAt
		st.LastVerifiedAt = m.local.LastTrustedServerUTC
		switch st.State {
		case "EXPIRED":
			st.Reason = "The trial or subscription has ended. Enter a valid activation code."
		case "LICENSE_SUSPENDED":
			st.Reason = "The license issuer has suspended this entitlement."
		case "LICENSE_REVOKED":
			st.Reason = "The license issuer no longer accepts this entitlement."
		default:
			st.Reason = "The license issuer rejected the device binding."
		}
		return st
	}
	if m.token == "" {
		st.State = "ACTIVATION_REQUIRED"
		st.Reason = "this Core-X installation has not been activated"
		return st
	}
	if m.claims.LicenseID == "" {
		st.State = "INVALID_LICENSE"
		st.Reason = "stored license token failed verification"
		return st
	}
	if !strings.EqualFold(m.claims.Product, m.cfg.Product) {
		st.State = "INVALID_LICENSE"
		st.Reason = "The stored license is for a different product."
		return st
	}
	if !m.stateExists {
		st.State = "VERIFICATION_REQUIRED"
		st.Reason = "trusted local license state is missing"
		return st
	}
	st.LicenseID, st.Plan, st.Trial = m.claims.LicenseID, m.claims.Plan, m.claims.Trial
	st.LicenseExpiresAt, st.LeaseExpiresAt = m.claims.LicenseExpiresAt, m.claims.LeaseExpiresAt
	st.LastVerifiedAt = m.local.LastTrustedServerUTC
	if m.claims.HostID != m.fingerprint.HostID || m.claims.DevicePublicKey != rawB64.EncodeToString(m.identity.PublicKey) {
		st.State = "HOST_MISMATCH"
		st.Reason = "license is bound to a different host or installation key"
		return st
	}
	if m.clockRolledBackLocked(now) {
		st.State = "CLOCK_ROLLBACK_DETECTED"
		st.Reason = "system clock moved behind trusted license time; online verification is required"
		return st
	}
	if m.claims.NotBefore != "" {
		if nb, _ := parseRFC3339(m.claims.NotBefore); now.Before(nb) {
			st.State = "LICENSE_NOT_YET_VALID"
			st.Reason = "license validity period has not started"
			return st
		}
	}
	licenseExpiry, _ := parseRFC3339(m.claims.LicenseExpiresAt)
	if !now.Before(licenseExpiry) {
		st.State = "EXPIRED"
		st.Reason = "The trial or subscription has ended. Enter a valid activation code."
		return st
	}
	leaseExpiry, _ := parseRFC3339(m.claims.LeaseExpiresAt)
	remaining := leaseExpiry.Sub(now)
	if remaining <= 0 {
		st.State = "VERIFICATION_REQUIRED"
		st.Reason = "Core-X has not completed online license verification within the allowed offline period"
		return st
	}
	st.OfflineRemainingSeconds = int64(remaining.Seconds())
	st.Warning = remaining <= OfflineLimit-OfflineWarnAfter // <= 24h remaining
	st.CanExecute = true
	if m.lastRefreshErr != "" {
		st.State = "OFFLINE_GRACE"
		st.Reason = "Online verification did not complete; the most recent signed offline lease remains valid."
	} else if m.claims.Trial {
		st.State = "TRIAL_ACTIVE"
	} else {
		st.State = "LICENSE_ACTIVE"
	}
	return st
}

func (m *Manager) CanExecute(now time.Time) (bool, Status) {
	st := m.Status(now)
	return st.CanExecute, st
}

func (m *Manager) Activate(ctx context.Context, activationCode string) (Status, error) {
	m.issuerMu.Lock()
	defer m.issuerMu.Unlock()
	return m.activate(ctx, activationCode)
}

func (m *Manager) activate(ctx context.Context, activationCode string) (Status, error) {
	m.mu.Lock()
	if len(m.vendorKey) != ed25519.PublicKeySize || strings.TrimSpace(m.cfg.ServerURL) == "" {
		m.mu.Unlock()
		return m.Status(time.Now()), errors.New("license server is not configured")
	}
	pub := rawB64.EncodeToString(m.identity.PublicKey)
	ts, nonce, proof, err := requestProof(m.identity.PrivateKey, m.cfg.Product, m.fingerprint.HostID, m.identity.InstallID, pub)
	req := ActivationRequest{ActivationCode: strings.TrimSpace(activationCode), Product: m.cfg.Product, Version: m.cfg.Version, HostID: m.fingerprint.HostID, Fingerprint: cloneStringMap(m.fingerprint.Components), FingerprintVer: m.fingerprint.Version, InstallID: m.identity.InstallID, DevicePublicKey: pub, Timestamp: ts, Nonce: nonce, Proof: proof}
	serverURL := m.cfg.ServerURL
	client := m.httpClient
	m.mu.Unlock()
	if err != nil {
		return m.Status(time.Now()), err
	}
	resp, err := postJSON(ctx, client, serverURL, "/api/v1/license/activate", req)
	if err != nil {
		// An invalid code for a different license must not change an active
		// entitlement, its offline status, or a persisted issuer denial.
		if req.ActivationCode == "" && !errors.Is(err, context.Canceled) {
			m.recordRefreshError(err)
		}
		return m.Status(time.Now()), err
	}
	m.mu.Lock()
	err = m.storeVerifiedTokenLocked(resp.Token)
	m.mu.Unlock()
	if err != nil {
		m.recordRefreshError(err)
		return m.Status(time.Now()), err
	}
	return m.Status(time.Now()), nil
}

func (m *Manager) Refresh(ctx context.Context) (Status, error) {
	m.issuerMu.Lock()
	defer m.issuerMu.Unlock()
	m.mu.Lock()
	if m.claims.LicenseID == "" {
		m.mu.Unlock()
		return m.activate(ctx, "")
	}
	pub := rawB64.EncodeToString(m.identity.PublicKey)
	licenseID := m.claims.LicenseID
	ts, nonce, proof, err := requestProof(m.identity.PrivateKey, m.cfg.Product, m.fingerprint.HostID, licenseID, pub)
	req := RefreshRequest{Product: m.cfg.Product, Version: m.cfg.Version, HostID: m.fingerprint.HostID, LicenseID: licenseID, DevicePublicKey: pub, Timestamp: ts, Nonce: nonce, Proof: proof}
	serverURL := m.cfg.ServerURL
	client := m.httpClient
	m.mu.Unlock()
	if err != nil {
		return m.Status(time.Now()), err
	}
	resp, err := postJSON(ctx, client, serverURL, "/api/v1/license/refresh", req)
	if err != nil {
		if !errors.Is(err, context.Canceled) {
			m.recordRefreshError(err)
		}
		return m.Status(time.Now()), err
	}
	m.mu.Lock()
	err = m.storeVerifiedTokenLocked(resp.Token)
	m.mu.Unlock()
	if err != nil {
		m.recordRefreshError(err)
		return m.Status(time.Now()), err
	}
	return m.Status(time.Now()), nil
}

func (m *Manager) recordRefreshError(err error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if err == nil {
		m.lastRefreshErr = ""
		m.local.LastError = ""
	} else {
		m.lastRefreshErr = safeError(err)
		m.local.LastError = m.lastRefreshErr
		if denied := issuerDenial(err); denied != "" {
			m.local.IssuerDenial = denied
		}
	}
	// A failed network request must never repair or re-sign state that was
	// already missing/tampered. Only a successfully verified vendor token may
	// re-establish trusted local state.
	if m.stateErr != nil || (m.token != "" && !m.stateExists) {
		return
	}
	if e := saveLocalState(m.statePath, m.local, m.identity.PrivateKey); e == nil {
		m.stateExists = true
	} else if m.local.IssuerDenial != "" {
		m.stateErr = e
		// Do not leave an older usable token on disk after a definite denial
		// when the local rejection cannot be persisted.
		_ = os.Remove(m.tokenPath)
	}
}

func safeError(err error) string {
	if err == nil {
		return ""
	}
	s := strings.TrimSpace(err.Error())
	if len(s) > 240 {
		s = s[:240]
	}
	return s
}

func cloneStringMap(in map[string]string) map[string]string {
	out := make(map[string]string, len(in))
	for k, v := range in {
		out[k] = v
	}
	return out
}

func (m *Manager) StartRefreshLoop(ctx context.Context) {
	if m == nil || strings.TrimSpace(m.cfg.ServerURL) == "" || len(m.vendorKey) != ed25519.PublicKeySize {
		return
	}
	period := m.cfg.RefreshPeriod
	if period <= 0 {
		period = DefaultRefresh
	}
	go func() {
		// Verify shortly after startup, then at the configured cadence. A failure
		// never extends the signed lease; it only records OFFLINE_GRACE state.
		t := time.NewTimer(15 * time.Second)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				refreshCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
				status, err := m.Refresh(refreshCtx)
				cancel()
				delay := period
				if err != nil && status.State == "ACTIVATION_REQUIRED" && delay > time.Minute {
					delay = time.Minute
				}
				t.Reset(delay)
			}
		}
	}()
}

func (m *Manager) MarshalStatus(now time.Time) []byte {
	b, _ := json.Marshal(m.Status(now))
	return b
}
