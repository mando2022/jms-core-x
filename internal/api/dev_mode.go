package api

import (
	"os"
	"strings"
)

// devModeEnabled controls whether dev-only helper endpoints are exposed.
//
// Default: disabled.
// Enable by setting DEV_MODE=1 (or true/on/yes).
func devModeEnabled() bool {
	v := strings.TrimSpace(strings.ToLower(os.Getenv("DEV_MODE")))
	return v == "1" || v == "true" || v == "yes" || v == "on"
}
