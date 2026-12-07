package api

import (
	"os"
	"strings"
)

// auditAdminEnabled gates destructive audit operations (purge/clear).
// Default: disabled.
// Enable with AUDIT_ADMIN_ENABLED=1 (or ADMIN_MODE=1).
func auditAdminEnabled() bool {
	get := func(k string) string { return strings.ToLower(strings.TrimSpace(os.Getenv(k))) }
	if v := get("AUDIT_ADMIN_ENABLED"); v != "" {
		return v == "1" || v == "true" || v == "yes" || v == "on"
	}
	if v := get("ADMIN_MODE"); v != "" {
		return v == "1" || v == "true" || v == "yes" || v == "on"
	}
	return false
}
