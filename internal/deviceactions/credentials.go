package deviceactions

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"discoverypro/internal/appdata"
)

type CredentialMode string

const (
	CredentialInherit CredentialMode = "inherit"
	CredentialCustom  CredentialMode = "custom"
	CredentialNone    CredentialMode = "none"
)

type GroupCredentialDefaults struct {
	GroupID      string         `json:"group_id"`
	Action       string         `json:"action"`
	UsernameMode CredentialMode `json:"username_mode"`
	Username     string         `json:"username,omitempty"`
	PasswordMode CredentialMode `json:"password_mode"`
	Password     string         `json:"-"`
	PasswordSet  bool           `json:"password_set"`
	Transport    string         `json:"transport"`
	UpdatedAt    string         `json:"updated_at,omitempty"`
}

type DeviceCredentialOverride struct {
	MAC           string         `json:"mac"`
	Action        string         `json:"action"`
	UsernameMode  CredentialMode `json:"username_mode"`
	Username      string         `json:"username,omitempty"`
	PasswordMode  CredentialMode `json:"password_mode"`
	Password      string         `json:"-"`
	PasswordSet   bool           `json:"password_set"`
	TransportMode CredentialMode `json:"transport_mode"`
	Transport     string         `json:"transport,omitempty"`
	UpdatedAt     string         `json:"updated_at,omitempty"`
}

type EffectiveCredential struct {
	Username          string `json:"username,omitempty"`
	Password          string `json:"-"`
	Transport         string `json:"transport"`
	UsernameAvailable bool   `json:"username_available"`
	PasswordAvailable bool   `json:"password_available"`
	PasswordEmpty     bool   `json:"password_empty"`
	UsernameSource    string `json:"username_source"`
	PasswordSource    string `json:"password_source"`
	TransportSource   string `json:"transport_source"`
}

type CredentialSummary struct {
	Configured        bool           `json:"configured"`
	Username          string         `json:"username,omitempty"`
	UsernameAvailable bool           `json:"username_available"`
	PasswordAvailable bool           `json:"password_available"`
	PasswordEmpty     bool           `json:"password_empty"`
	Transport         string         `json:"transport,omitempty"`
	UsernameSource    string         `json:"username_source,omitempty"`
	PasswordSource    string         `json:"password_source,omitempty"`
	TransportSource   string         `json:"transport_source,omitempty"`
	UsernameMode      CredentialMode `json:"username_mode,omitempty"`
	PasswordMode      CredentialMode `json:"password_mode,omitempty"`
	TransportMode     CredentialMode `json:"transport_mode,omitempty"`
	UpdatedAt         string         `json:"updated_at,omitempty"`
	GroupRevision     string         `json:"group_revision,omitempty"`
}

// DeviceCredential is retained for compatibility with existing callers/tests.
// New code should use ResolveEffectiveCredential.
type DeviceCredential struct {
	MAC       string `json:"mac"`
	Username  string `json:"username"`
	Password  string `json:"-"`
	Transport string `json:"transport"`
	UpdatedAt string `json:"updated_at"`
}

func CanonicalMAC(v string) string {
	v = strings.ToLower(strings.TrimSpace(v))
	v = strings.ReplaceAll(v, "-", ":")
	return v
}

func credentialKey() ([]byte, error) {
	layout, err := appdata.Prepare()
	if err != nil {
		return nil, err
	}
	b, err := os.ReadFile(filepath.Join(layout.DataDir, "auth_secret.bin"))
	if err != nil {
		return nil, fmt.Errorf("read auth secret: %w", err)
	}
	if len(b) < 32 {
		return nil, errors.New("auth secret too short")
	}
	sum := sha256.Sum256(append([]byte("COREX::DEVICE-ACTIONS::CREDENTIALS::V2\x00"), b...))
	return sum[:], nil
}

func legacyCredentialKey() ([]byte, error) {
	layout, err := appdata.Prepare()
	if err != nil {
		return nil, err
	}
	b, err := os.ReadFile(filepath.Join(layout.DataDir, "auth_secret.bin"))
	if err != nil {
		return nil, fmt.Errorf("read auth secret: %w", err)
	}
	if len(b) < 32 {
		return nil, errors.New("auth secret too short")
	}
	sum := sha256.Sum256(append([]byte("COREX::DEVICE-ACTIONS::CREDENTIALS::V1\x00"), b...))
	return sum[:], nil
}

func decryptLegacyPassword(encoded string) (string, error) {
	key, err := legacyCredentialKey()
	if err != nil {
		return "", err
	}
	raw, err := base64.RawStdEncoding.DecodeString(strings.TrimSpace(encoded))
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
	if len(raw) < gcm.NonceSize() {
		return "", errors.New("legacy credential ciphertext too short")
	}
	pt, err := gcm.Open(nil, raw[:gcm.NonceSize()], raw[gcm.NonceSize():], []byte("corex-device-credential"))
	if err != nil {
		return "", errors.New("legacy credential decrypt failed")
	}
	return string(pt), nil
}

func encryptPassword(password string) (string, error) {
	key, err := credentialKey()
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
	ct := gcm.Seal(nil, nonce, []byte(password), []byte("corex-device-action-credential-v2"))
	return base64.RawStdEncoding.EncodeToString(append(nonce, ct...)), nil
}

func decryptPassword(encoded string) (string, error) {
	key, err := credentialKey()
	if err != nil {
		return "", err
	}
	raw, err := base64.RawStdEncoding.DecodeString(strings.TrimSpace(encoded))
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
	if len(raw) < gcm.NonceSize() {
		return "", errors.New("credential ciphertext too short")
	}
	pt, err := gcm.Open(nil, raw[:gcm.NonceSize()], raw[gcm.NonceSize():], []byte("corex-device-action-credential-v2"))
	if err != nil {
		return "", errors.New("credential decrypt failed")
	}
	return string(pt), nil
}

func normalizeTransport(v string) string {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case "http":
		return "http"
	case "auto":
		return "auto"
	default:
		return "https"
	}
}

func normalizeGroupMode(v CredentialMode) CredentialMode {
	switch CredentialMode(strings.ToLower(strings.TrimSpace(string(v)))) {
	case CredentialCustom:
		return CredentialCustom
	case CredentialNone:
		return CredentialNone
	default:
		return CredentialNone
	}
}

func normalizeDeviceMode(v CredentialMode) CredentialMode {
	switch CredentialMode(strings.ToLower(strings.TrimSpace(string(v)))) {
	case CredentialCustom:
		return CredentialCustom
	case CredentialNone:
		return CredentialNone
	default:
		return CredentialInherit
	}
}

func SaveGroupCredentialDefaults(db *sql.DB, d GroupCredentialDefaults) error {
	if db == nil {
		return errors.New("trusted DB not initialized")
	}
	d.GroupID = strings.TrimSpace(d.GroupID)
	d.Action = normalizeAction(d.Action)
	if d.GroupID == "" {
		return errors.New("group_id required")
	}
	var typ string
	if err := db.QueryRow(`SELECT lower(group_type) FROM groups WHERE id=?`, d.GroupID).Scan(&typ); err != nil {
		return err
	}
	if typ != "firmware" {
		return errors.New("defaults can only be attached to firmware groups")
	}
	d.UsernameMode = normalizeGroupMode(d.UsernameMode)
	d.PasswordMode = normalizeGroupMode(d.PasswordMode)
	if d.UsernameMode == CredentialCustom && strings.TrimSpace(d.Username) == "" {
		return errors.New("custom group username cannot be empty; choose none if no username should be configured")
	}
	username := strings.TrimSpace(d.Username)
	if d.UsernameMode != CredentialCustom {
		username = ""
	}
	passwordEnc := ""
	if d.PasswordMode == CredentialCustom {
		var err error
		passwordEnc, err = encryptPassword(d.Password) // empty password is valid and explicit
		if err != nil {
			return err
		}
	}
	now := time.Now().UTC().Format(time.RFC3339Nano)
	_, err := db.Exec(`INSERT INTO group_action_credentials(group_id,action,username_mode,username_value,password_mode,password_enc,transport,updated_at)
        VALUES(?,?,?,?,?,?,?,?) ON CONFLICT(group_id,action) DO UPDATE SET username_mode=excluded.username_mode,username_value=excluded.username_value,password_mode=excluded.password_mode,password_enc=excluded.password_enc,transport=excluded.transport,updated_at=excluded.updated_at`,
		d.GroupID, d.Action, string(d.UsernameMode), username, string(d.PasswordMode), passwordEnc, normalizeTransport(d.Transport), now)
	return err
}

func GetGroupCredentialDefaults(db *sql.DB, groupID, action string) (GroupCredentialDefaults, error) {
	if db == nil {
		return GroupCredentialDefaults{}, errors.New("trusted DB not initialized")
	}
	var d GroupCredentialDefaults
	var enc string
	err := db.QueryRow(`SELECT group_id,action,username_mode,username_value,password_mode,password_enc,transport,updated_at FROM group_action_credentials WHERE group_id=? AND action=?`, strings.TrimSpace(groupID), normalizeAction(action)).
		Scan(&d.GroupID, &d.Action, &d.UsernameMode, &d.Username, &d.PasswordMode, &enc, &d.Transport, &d.UpdatedAt)
	if err != nil {
		return d, err
	}
	d.PasswordSet = d.PasswordMode == CredentialCustom
	if d.PasswordSet {
		d.Password, err = decryptPassword(enc)
		if err != nil {
			return GroupCredentialDefaults{}, err
		}
	}
	return d, nil
}

func GroupCredentialInfo(db *sql.DB, groupID, action string) CredentialSummary {
	d, err := GetGroupCredentialDefaults(db, groupID, action)
	if err != nil {
		return CredentialSummary{}
	}
	return CredentialSummary{
		Configured: d.UsernameMode == CredentialCustom || d.PasswordMode == CredentialCustom,
		Username:   d.Username, UsernameAvailable: d.UsernameMode == CredentialCustom,
		PasswordAvailable: d.PasswordMode == CredentialCustom, PasswordEmpty: d.PasswordMode == CredentialCustom && d.Password == "",
		Transport: d.Transport, UsernameSource: "group", PasswordSource: "group", TransportSource: "group",
		UsernameMode: d.UsernameMode, PasswordMode: d.PasswordMode, TransportMode: CredentialCustom, UpdatedAt: d.UpdatedAt,
	}
}

func DeleteGroupCredentialDefaults(db *sql.DB, groupID, action string) error {
	if db == nil {
		return errors.New("trusted DB not initialized")
	}
	_, err := db.Exec(`DELETE FROM group_action_credentials WHERE group_id=? AND action=?`, strings.TrimSpace(groupID), normalizeAction(action))
	return err
}

func SaveDeviceCredentialOverride(db *sql.DB, o DeviceCredentialOverride) error {
	if db == nil {
		return errors.New("trusted DB not initialized")
	}
	o.MAC = CanonicalMAC(o.MAC)
	o.Action = normalizeAction(o.Action)
	if o.MAC == "" {
		return errors.New("mac required")
	}
	o.UsernameMode = normalizeDeviceMode(o.UsernameMode)
	o.PasswordMode = normalizeDeviceMode(o.PasswordMode)
	o.TransportMode = normalizeDeviceMode(o.TransportMode)
	if o.UsernameMode == CredentialCustom && strings.TrimSpace(o.Username) == "" {
		return errors.New("custom device username cannot be empty; choose inherit or none instead")
	}
	if o.TransportMode == CredentialNone {
		return errors.New("transport mode cannot be none")
	}
	username := strings.TrimSpace(o.Username)
	if o.UsernameMode != CredentialCustom {
		username = ""
	}
	enc := ""
	if o.PasswordMode == CredentialCustom {
		var err error
		enc, err = encryptPassword(o.Password) // empty password is a valid explicit override
		if err != nil {
			return err
		}
	}
	transport := normalizeTransport(o.Transport)
	if o.TransportMode != CredentialCustom {
		transport = "https"
	}
	now := time.Now().UTC().Format(time.RFC3339Nano)
	_, err := db.Exec(`INSERT INTO device_action_credential_overrides(mac,action,username_mode,username_value,password_mode,password_enc,transport_mode,transport,updated_at)
        VALUES(?,?,?,?,?,?,?,?,?) ON CONFLICT(mac,action) DO UPDATE SET username_mode=excluded.username_mode,username_value=excluded.username_value,password_mode=excluded.password_mode,password_enc=excluded.password_enc,transport_mode=excluded.transport_mode,transport=excluded.transport,updated_at=excluded.updated_at`,
		o.MAC, o.Action, string(o.UsernameMode), username, string(o.PasswordMode), enc, string(o.TransportMode), transport, now)
	return err
}

func GetDeviceCredentialOverride(db *sql.DB, mac, action string) (DeviceCredentialOverride, error) {
	if db == nil {
		return DeviceCredentialOverride{}, errors.New("trusted DB not initialized")
	}
	var o DeviceCredentialOverride
	var enc string
	err := db.QueryRow(`SELECT mac,action,username_mode,username_value,password_mode,password_enc,transport_mode,transport,updated_at FROM device_action_credential_overrides WHERE lower(replace(mac,'-',':'))=? AND action=?`, CanonicalMAC(mac), normalizeAction(action)).
		Scan(&o.MAC, &o.Action, &o.UsernameMode, &o.Username, &o.PasswordMode, &enc, &o.TransportMode, &o.Transport, &o.UpdatedAt)
	if err != nil {
		return o, err
	}
	o.PasswordSet = o.PasswordMode == CredentialCustom
	if o.PasswordSet {
		o.Password, err = decryptPassword(enc)
		if err != nil {
			return DeviceCredentialOverride{}, err
		}
	}
	return o, nil
}

// DeviceCredentialOverrideInfo returns only the safe, persisted override state.
// It deliberately does not require a Firmware Group or an enabled action capability,
// so Management Access can be configured independently from onboarding/control readiness.
func DeviceCredentialOverrideInfo(db *sql.DB, mac, action string) CredentialSummary {
	o, err := GetDeviceCredentialOverride(db, mac, action)
	if err != nil {
		return CredentialSummary{
			Configured: false, Transport: "https",
			UsernameMode: CredentialInherit, PasswordMode: CredentialInherit, TransportMode: CredentialInherit,
		}
	}
	configured := o.UsernameMode != CredentialInherit || o.PasswordMode != CredentialInherit || o.TransportMode != CredentialInherit
	s := CredentialSummary{
		Configured:   configured,
		UsernameMode: o.UsernameMode, PasswordMode: o.PasswordMode, TransportMode: o.TransportMode, UpdatedAt: o.UpdatedAt,
		UsernameSource: "device_override", PasswordSource: "device_override", TransportSource: "device_override",
	}
	if o.UsernameMode == CredentialCustom {
		s.Username = o.Username
		s.UsernameAvailable = true
	}
	if o.PasswordMode == CredentialCustom {
		s.PasswordAvailable = true
		s.PasswordEmpty = o.Password == ""
	}
	if o.TransportMode == CredentialCustom {
		s.Transport = normalizeTransport(o.Transport)
	} else {
		s.Transport = "https"
	}
	return s
}

func DeleteDeviceCredentialOverride(db *sql.DB, mac, action string) error {
	if db == nil {
		return errors.New("trusted DB not initialized")
	}
	_, err := db.Exec(`DELETE FROM device_action_credential_overrides WHERE lower(replace(mac,'-',':'))=? AND action=?`, CanonicalMAC(mac), normalizeAction(action))
	return err
}

func ResolveEffectiveCredential(db *sql.DB, mac, groupID, action string) (EffectiveCredential, CredentialSummary, error) {
	action = normalizeAction(action)
	eff := EffectiveCredential{Transport: "https", UsernameSource: "missing", PasswordSource: "missing", TransportSource: "default"}
	summary := CredentialSummary{Transport: "https", UsernameMode: CredentialInherit, PasswordMode: CredentialInherit, TransportMode: CredentialInherit}

	g, gerr := GetGroupCredentialDefaults(db, groupID, action)
	if gerr == nil {
		summary.GroupRevision = g.UpdatedAt
		if g.UsernameMode == CredentialCustom {
			eff.Username = g.Username
			eff.UsernameAvailable = true
			eff.UsernameSource = "group"
		}
		if g.PasswordMode == CredentialCustom {
			eff.Password = g.Password
			eff.PasswordAvailable = true
			eff.PasswordEmpty = g.Password == ""
			eff.PasswordSource = "group"
		}
		eff.Transport = normalizeTransport(g.Transport)
		eff.TransportSource = "group"
	} else if !errors.Is(gerr, sql.ErrNoRows) {
		return eff, summary, gerr
	}

	o, oerr := GetDeviceCredentialOverride(db, mac, action)
	if oerr == nil {
		summary.UsernameMode, summary.PasswordMode, summary.TransportMode = o.UsernameMode, o.PasswordMode, o.TransportMode
		summary.UpdatedAt = o.UpdatedAt
		switch o.UsernameMode {
		case CredentialCustom:
			eff.Username = o.Username
			eff.UsernameAvailable = true
			eff.UsernameSource = "device"
		case CredentialNone:
			eff.Username = ""
			eff.UsernameAvailable = false
			eff.UsernameSource = "none"
		}
		switch o.PasswordMode {
		case CredentialCustom:
			eff.Password = o.Password
			eff.PasswordAvailable = true
			eff.PasswordEmpty = o.Password == ""
			eff.PasswordSource = "device"
		case CredentialNone:
			eff.Password = ""
			eff.PasswordAvailable = false
			eff.PasswordEmpty = false
			eff.PasswordSource = "none"
		}
		if o.TransportMode == CredentialCustom {
			eff.Transport = normalizeTransport(o.Transport)
			eff.TransportSource = "device"
		}
	} else if !errors.Is(oerr, sql.ErrNoRows) {
		return eff, summary, oerr
	}

	summary.Configured = eff.UsernameAvailable || eff.PasswordAvailable
	summary.Username = eff.Username
	summary.UsernameAvailable, summary.PasswordAvailable, summary.PasswordEmpty = eff.UsernameAvailable, eff.PasswordAvailable, eff.PasswordEmpty
	summary.Transport = eff.Transport
	summary.UsernameSource, summary.PasswordSource, summary.TransportSource = eff.UsernameSource, eff.PasswordSource, eff.TransportSource
	return eff, summary, nil
}

// ResolveManagementAccessCredential exposes the existing Core-X Management
// Access precedence (device override first, firmware-group defaults otherwise)
// without making feature code depend on reboot semantics. The persisted rows are
// intentionally unchanged for continuity with existing installations.
func ResolveManagementAccessCredential(db *sql.DB, mac, groupID string) (EffectiveCredential, CredentialSummary, error) {
	return ResolveEffectiveCredential(db, mac, groupID, ActionReboot)
}

// SaveCredential is the compatibility wrapper used by old UI/tests. It now stores
// a device-level custom/custom/custom override. Empty passwords are intentionally valid.
func SaveCredential(db *sql.DB, mac, username, password, transport string) error {
	return SaveDeviceCredentialOverride(db, DeviceCredentialOverride{MAC: mac, Action: ActionReboot, UsernameMode: CredentialCustom, Username: strings.TrimSpace(username), PasswordMode: CredentialCustom, Password: password, TransportMode: CredentialCustom, Transport: transport})
}

func GetCredential(db *sql.DB, mac string) (DeviceCredential, error) {
	c, err := ResolveCapabilityFromFirmwareGroup(db, mac, ActionReboot)
	if err != nil {
		return DeviceCredential{}, err
	}
	eff, _, err := ResolveEffectiveCredential(db, mac, c.GroupID, ActionReboot)
	if err != nil {
		return DeviceCredential{}, err
	}
	if !eff.UsernameAvailable && !eff.PasswordAvailable {
		return DeviceCredential{}, sql.ErrNoRows
	}
	return DeviceCredential{MAC: CanonicalMAC(mac), Username: eff.Username, Password: eff.Password, Transport: eff.Transport}, nil
}

func CredentialInfo(db *sql.DB, mac string) CredentialSummary {
	c, err := ResolveCapabilityFromFirmwareGroup(db, mac, ActionReboot)
	if err != nil {
		return CredentialSummary{}
	}
	_, s, err := ResolveEffectiveCredential(db, mac, c.GroupID, ActionReboot)
	if err != nil {
		return CredentialSummary{}
	}
	return s
}

func DeleteCredential(db *sql.DB, mac string) error {
	return DeleteDeviceCredentialOverride(db, mac, ActionReboot)
}

// ReadGroupCredentialInfo is the error-aware variant used by V2.0 APIs. A
// missing row is a valid unconfigured state; decrypt/DB errors are propagated so
// the UI never mistakes unreadable credentials for empty credentials.
func ReadGroupCredentialInfo(db *sql.DB, groupID, action string) (CredentialSummary, error) {
	d, err := GetGroupCredentialDefaults(db, groupID, action)
	if errors.Is(err, sql.ErrNoRows) {
		return CredentialSummary{Configured: false, Transport: "https", UsernameMode: CredentialNone, PasswordMode: CredentialNone, TransportMode: CredentialCustom}, nil
	}
	if err != nil {
		return CredentialSummary{}, err
	}
	return CredentialSummary{
		Configured: d.UsernameMode == CredentialCustom || d.PasswordMode == CredentialCustom,
		Username:   d.Username, UsernameAvailable: d.UsernameMode == CredentialCustom,
		PasswordAvailable: d.PasswordMode == CredentialCustom, PasswordEmpty: d.PasswordMode == CredentialCustom && d.Password == "",
		Transport: d.Transport, UsernameSource: "group", PasswordSource: "group", TransportSource: "group",
		UsernameMode: d.UsernameMode, PasswordMode: d.PasswordMode, TransportMode: CredentialCustom, UpdatedAt: d.UpdatedAt,
	}, nil
}

// ReadDeviceCredentialOverrideInfo is error-aware and intentionally returns no
// secret material. Only sql.ErrNoRows becomes the normal inherit defaults.
func ReadDeviceCredentialOverrideInfo(db *sql.DB, mac, action string) (CredentialSummary, error) {
	o, err := GetDeviceCredentialOverride(db, mac, action)
	if errors.Is(err, sql.ErrNoRows) {
		return CredentialSummary{Configured: false, Transport: "https", UsernameMode: CredentialInherit, PasswordMode: CredentialInherit, TransportMode: CredentialInherit}, nil
	}
	if err != nil {
		return CredentialSummary{}, err
	}
	configured := o.UsernameMode != CredentialInherit || o.PasswordMode != CredentialInherit || o.TransportMode != CredentialInherit
	s := CredentialSummary{Configured: configured, UsernameMode: o.UsernameMode, PasswordMode: o.PasswordMode, TransportMode: o.TransportMode, UpdatedAt: o.UpdatedAt, UsernameSource: "device_override", PasswordSource: "device_override", TransportSource: "device_override"}
	if o.UsernameMode == CredentialCustom {
		s.Username = o.Username
		s.UsernameAvailable = true
	}
	if o.PasswordMode == CredentialCustom {
		s.PasswordAvailable = true
		s.PasswordEmpty = o.Password == ""
	}
	if o.TransportMode == CredentialCustom {
		s.Transport = normalizeTransport(o.Transport)
	} else {
		s.Transport = "https"
	}
	return s, nil
}

// DeleteGroupActionConfig removes a firmware group's action capability and
// default management credentials as one transaction. It is intentionally
// scoped to one action so future capabilities can coexist safely.
func DeleteGroupActionConfig(db *sql.DB, groupID, action string) error {
	if db == nil {
		return errors.New("trusted DB not initialized")
	}
	groupID = strings.TrimSpace(groupID)
	action = normalizeAction(action)
	if groupID == "" {
		return errors.New("group_id required")
	}
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err = tx.Exec(`DELETE FROM group_action_credentials WHERE group_id=? AND action=?`, groupID, action); err != nil {
		return err
	}
	if _, err = tx.Exec(`DELETE FROM group_action_capabilities WHERE group_id=? AND action=?`, groupID, action); err != nil {
		return err
	}
	return tx.Commit()
}
