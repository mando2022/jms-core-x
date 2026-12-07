package licensing

import "time"

const (
	ProductName       = "Core-X"
	ProductID         = "core-x"
	FingerprintV1     = 1
	DefaultRefresh    = 12 * time.Hour
	OfflineLimit      = 144 * time.Hour
	OfflineWarnAfter  = 120 * time.Hour
	ClockRollbackSkew = 5 * time.Minute
	ClockCheckpoint   = 15 * time.Minute
)

type Config struct {
	DataDir       string
	ServerURL     string
	PublicKeyB64  string
	Enforce       bool
	Product       string
	Version       string
	RefreshPeriod time.Duration
}

type Fingerprint struct {
	Version     int               `json:"version"`
	HostID      string            `json:"host_id"`
	Components  map[string]string `json:"components"`
	SourceCount int               `json:"source_count"`
}

type Claims struct {
	Version          int      `json:"version"`
	Product          string   `json:"product"`
	LicenseID        string   `json:"license_id"`
	Plan             string   `json:"plan"`
	Trial            bool     `json:"trial"`
	HostID           string   `json:"host_id"`
	DevicePublicKey  string   `json:"device_public_key"`
	IssuedAt         string   `json:"issued_at"`
	NotBefore        string   `json:"not_before,omitempty"`
	LicenseExpiresAt string   `json:"license_expires_at"`
	LeaseExpiresAt   string   `json:"lease_expires_at"`
	Features         []string `json:"features,omitempty"`
}

type TokenEnvelope struct {
	Payload   string `json:"payload"`
	Signature string `json:"signature"`
}

type Status struct {
	State                   string `json:"state"`
	EnforcementEnabled      bool   `json:"enforcement_enabled"`
	CanExecute              bool   `json:"can_execute"`
	Warning                 bool   `json:"warning"`
	Reason                  string `json:"reason,omitempty"`
	HostID                  string `json:"host_id"`
	FingerprintVersion      int    `json:"fingerprint_version"`
	LicenseID               string `json:"license_id,omitempty"`
	Plan                    string `json:"plan,omitempty"`
	Trial                   bool   `json:"trial"`
	LicenseExpiresAt        string `json:"license_expires_at,omitempty"`
	LeaseExpiresAt          string `json:"lease_expires_at,omitempty"`
	LastVerifiedAt          string `json:"last_verified_at,omitempty"`
	OfflineRemainingSeconds int64  `json:"offline_remaining_seconds,omitempty"`
	ServerConfigured        bool   `json:"server_configured"`
	LastError               string `json:"last_error,omitempty"`
}

type ActivationRequest struct {
	ActivationCode  string            `json:"activation_code,omitempty"`
	Product         string            `json:"product"`
	Version         string            `json:"version"`
	HostID          string            `json:"host_id"`
	Fingerprint     map[string]string `json:"fingerprint"`
	FingerprintVer  int               `json:"fingerprint_version"`
	InstallID       string            `json:"install_id"`
	DevicePublicKey string            `json:"device_public_key"`
	Timestamp       string            `json:"timestamp"`
	Nonce           string            `json:"nonce"`
	Proof           string            `json:"proof"`
}

type RefreshRequest struct {
	Product         string `json:"product"`
	Version         string `json:"version"`
	HostID          string `json:"host_id"`
	LicenseID       string `json:"license_id"`
	DevicePublicKey string `json:"device_public_key"`
	Timestamp       string `json:"timestamp"`
	Nonce           string `json:"nonce"`
	Proof           string `json:"proof"`
}

type LicenseResponse struct {
	Token string `json:"token"`
}
