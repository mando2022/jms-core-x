package api

import (
	"os"
	"strings"
)

// telegramEnabled controls whether the Telegram channel routes are exposed.
//
// Behaviour:
//   - Default: enabled (but Telegram sending remains effectively disabled until
//     notification_telegram_config.enabled=1 and a bot token + chat ids are configured).
//   - To disable in an environment (ops toggle): set TELEGRAM_ENABLED=0/false/off.
func telegramEnabled() bool {
	v := strings.TrimSpace(strings.ToLower(os.Getenv("TELEGRAM_ENABLED")))
	if v == "" {
		return true
	}
	if v == "0" || v == "false" || v == "no" || v == "off" || v == "disabled" {
		return false
	}
	return true
}
