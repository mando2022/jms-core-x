package licensing

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"sort"
	"strings"
)

func BuildFingerprint(facts map[string]string) (Fingerprint, error) {
	components := make(map[string]string)
	for k, v := range facts {
		k = strings.ToLower(strings.TrimSpace(k))
		v = normalizeHardwareValue(v)
		if k == "" || v == "" || isPlaceholderHardwareValue(v) {
			continue
		}
		components[k] = hashText(k + "\x00" + v)
	}
	if len(components) == 0 {
		return Fingerprint{}, errors.New("no stable host identity facts available")
	}

	// Prefer SMBIOS system UUID as the primary host anchor when available. The
	// device Ed25519 key separately prevents copying the installation to another
	// machine with a cloned UUID. Baseboard/BIOS/disk hashes remain reconciliation
	// evidence for the licensing server, so replacing an SSD or updating BIOS does
	// not normally change HostID when the platform UUID remains stable.
	parts := make([]string, 0, 3)
	if v := components["system_uuid"]; v != "" {
		parts = append(parts, "system_uuid="+v)
	} else {
		for _, k := range []string{"baseboard_serial", "bios_serial"} {
			if v := components[k]; v != "" {
				parts = append(parts, k+"="+v)
			}
		}
	}
	if len(parts) == 0 {
		keys := make([]string, 0, len(components))
		for k := range components {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			parts = append(parts, k+"="+components[k])
		}
	}
	return Fingerprint{
		Version:     FingerprintV1,
		HostID:      hashText("core-x-host-v1\x00" + strings.Join(parts, "\x00")),
		Components:  components,
		SourceCount: len(components),
	}, nil
}

func normalizeHardwareValue(v string) string {
	return strings.ToUpper(strings.Join(strings.Fields(strings.TrimSpace(v)), " "))
}

func isPlaceholderHardwareValue(v string) bool {
	s := strings.ReplaceAll(strings.ReplaceAll(strings.ToLower(strings.TrimSpace(v)), "-", ""), " ", "")
	switch s {
	case "", "none", "null", "unknown", "defaultstring", "tobefilledbyo.e.m.", "tobefilledbyoem", "systemserialnumber", "00000000000000000000000000000000", "ffffffffffffffffffffffffffffffff":
		return true
	default:
		return false
	}
}

func hashText(v string) string {
	s := sha256.Sum256([]byte(v))
	return hex.EncodeToString(s[:])
}
