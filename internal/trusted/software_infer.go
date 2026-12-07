package trusted

import "strings"

// InferSoftwareGroups
// القرار النهائي:
// 1) Fingerprint
// 2) Detected info (type / description)
// 3) Vendor
func InferSoftwareGroups(
	fingerprint string,
	detectedType string,
	detectedDescription string,
	vendor string,
) []string {

	// 1) Fingerprint (الأقوى)
	if gid := inferFromFingerprint(fingerprint); gid != "" {
		return []string{gid}
	}

	// 2) Detected info
	if gid := inferFromDetected(detectedType, detectedDescription); gid != "" {
		return []string{gid}
	}

	// 3) Vendor (fallback)
	if gid := inferFromVendor(vendor); gid != "" {
		return []string{gid}
	}

	return nil
}

/* ---------------- helpers ---------------- */

func inferFromFingerprint(fp string) string {
	fp = strings.ToLower(fp)

	switch {
	case strings.Contains(fp, "dd-wrt"), strings.Contains(fp, "ddwrt"):
		return "software-ddwrt"

	case strings.Contains(fp, "realtek"), strings.Contains(fp, "rtl"):
		return "software-realtek"

	case strings.Contains(fp, "mikrotik"), strings.Contains(fp, "routeros"):
		return "software-mikrotik"

	case strings.Contains(fp, "openwrt"):
		return "software-openwrt"

	case strings.Contains(fp, "ubnt"), strings.Contains(fp, "ubiquiti"):
		return "software-ubnt"
	}

	return ""
}

func inferFromDetected(t, desc string) string {
	t = strings.ToLower(t)
	desc = strings.ToLower(desc)

	blob := t + " " + desc

	switch {
	case strings.Contains(blob, "openwrt"):
		return "software-openwrt"

	case strings.Contains(blob, "ubiquiti"), strings.Contains(blob, "ubnt"):
		return "software-ubnt"

	case strings.Contains(blob, "mikrotik"), strings.Contains(blob, "routeros"):
		return "software-mikrotik"

	case strings.Contains(blob, "realtek"), strings.Contains(blob, "rtl"):
		return "software-realtek"
	}

	return ""
}

func inferFromVendor(v string) string {
	v = strings.ToLower(v)

	switch {
	case strings.Contains(v, "mikrotik"):
		return "software-mikrotik"

	case strings.Contains(v, "ubiquiti"):
		return "software-ubnt"

	case strings.Contains(v, "realtek"):
		return "software-realtek"
	}

	return ""
}
