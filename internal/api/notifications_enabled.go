package api

import (
	"os"
	"strings"
)

// notificationsEnabled controls whether the notifications subsystem routes are exposed.
//
// This feature has graduated from Beta.
//
// Behaviour:
//   - Default: enabled.
//   - To disable in an environment (ops toggle): set NOTIFICATIONS_ENABLED=0/false/off.
//
// NOTE: We intentionally treat an unset env as enabled to match the "stable foundation" goal.
func notificationsEnabled() bool {
	v := strings.TrimSpace(strings.ToLower(os.Getenv("NOTIFICATIONS_ENABLED")))
	if v == "" {
		return true
	}
	// falsey
	if v == "0" || v == "false" || v == "no" || v == "off" || v == "disabled" {
		return false
	}
	return true
}
