package deviceactions

import (
	"crypto/sha256"
	"crypto/x509"
	"database/sql"
	"encoding/hex"
	"errors"
	"strings"
	"time"
)

func certSHA256(cert *x509.Certificate) string {
	if cert == nil {
		return ""
	}
	sum := sha256.Sum256(cert.Raw)
	return strings.ToLower(hex.EncodeToString(sum[:]))
}

func CheckHTTPSCertCandidate(db *sql.DB, mac string, cert *x509.Certificate, candidate *string) error {
	if db == nil || strings.TrimSpace(mac) == "" || cert == nil {
		return nil
	}
	mac = CanonicalMAC(mac)
	fp := certSHA256(cert)
	now := time.Now().UTC().Format(time.RFC3339)
	var stored string
	err := db.QueryRow(`SELECT cert_sha256 FROM device_action_https_cert_keys WHERE mac=?`, mac).Scan(&stored)
	if errors.Is(err, sql.ErrNoRows) {
		if candidate != nil {
			*candidate = fp
		}
		return nil
	}
	if err != nil {
		return err
	}
	if !strings.EqualFold(strings.TrimSpace(stored), fp) {
		return securityError("https certificate changed for managed device")
	}
	_, _ = db.Exec(`UPDATE device_action_https_cert_keys SET last_seen=? WHERE mac=?`, now, mac)
	return nil
}

func CommitHTTPSCertCandidate(db *sql.DB, mac, fp string) error {
	if db == nil || strings.TrimSpace(mac) == "" || strings.TrimSpace(fp) == "" {
		return nil
	}
	mac = CanonicalMAC(mac)
	fp = strings.ToLower(strings.TrimSpace(fp))
	now := time.Now().UTC().Format(time.RFC3339)

	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()

	var stored string
	err = tx.QueryRow(`SELECT cert_sha256 FROM device_action_https_cert_keys WHERE mac=?`, mac).Scan(&stored)
	if errors.Is(err, sql.ErrNoRows) {
		if _, err = tx.Exec(`INSERT INTO device_action_https_cert_keys(mac,cert_sha256,first_seen,last_seen) VALUES(?,?,?,?)`, mac, fp, now, now); err != nil {
			return err
		}
		return tx.Commit()
	}
	if err != nil {
		return err
	}
	if !strings.EqualFold(strings.TrimSpace(stored), fp) {
		return securityError("https certificate changed during first-use trust")
	}
	if _, err = tx.Exec(`UPDATE device_action_https_cert_keys SET last_seen=? WHERE mac=?`, now, mac); err != nil {
		return err
	}
	return tx.Commit()
}

// CheckOrLearnHTTPSCert is retained for compatibility with focused tests and
// callers outside the authenticated action flow. New action clients use the
// candidate/commit sequence so trust is persisted only after authenticated success.
func CheckOrLearnHTTPSCert(db *sql.DB, mac string, cert *x509.Certificate) error {
	var candidate string
	if err := CheckHTTPSCertCandidate(db, mac, cert, &candidate); err != nil {
		return err
	}
	return CommitHTTPSCertCandidate(db, mac, candidate)
}

func HTTPSCertInfo(db *sql.DB, mac string) (map[string]string, error) {
	var fp, first, last string
	err := db.QueryRow(`SELECT cert_sha256,first_seen,last_seen FROM device_action_https_cert_keys WHERE mac=?`, CanonicalMAC(mac)).Scan(&fp, &first, &last)
	if err != nil {
		return nil, err
	}
	return map[string]string{"mac": CanonicalMAC(mac), "cert_sha256": fp, "first_seen": first, "last_seen": last}, nil
}
func ResetHTTPSCert(db *sql.DB, mac string) error {
	_, err := db.Exec(`DELETE FROM device_action_https_cert_keys WHERE mac=?`, CanonicalMAC(mac))
	return err
}
