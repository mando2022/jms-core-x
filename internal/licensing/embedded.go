package licensing

import (
	"errors"
	"net/url"
	"strings"
)

// These values are intentionally not secrets. Official JMS release builds set
// them with -ldflags -X so a deployed Core-X binary has an immutable vendor
// verification key and production policy. The private signing key NEVER ships
// with Core-X.
var (
	EmbeddedVendorPublicKey  string
	EmbeddedLicenseServerURL string
	EmbeddedEnforcement      string
	EmbeddedQA               string
)

func EnforcementEmbedded() bool { return parseBoolValue(EmbeddedEnforcement) }
func QAEmbedded() bool          { return parseBoolValue(EmbeddedQA) && !EnforcementEmbedded() }

func ValidateEmbeddedBuild() error {
	if !EnforcementEmbedded() {
		return errors.New("the release executable must enforce licensing")
	}
	if _, err := parseVendorPublicKey(EmbeddedVendorPublicKey); err != nil {
		return errors.New("a valid embedded Ed25519 verification key is required")
	}
	u, err := url.Parse(strings.TrimSpace(EmbeddedLicenseServerURL))
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return errors.New("an HTTPS license issuer URL without credentials, query or fragment is required")
	}
	return nil
}
