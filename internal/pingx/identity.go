package pingx

import (
	"errors"
	"strings"
)

// ErrBlankDeviceID is returned whenever monitoring persistence is asked to
// create or address state for an empty/whitespace-only managed-device identity.
// A blank identity must never become a ping sample, health row, snapshot, or
// monitoring metadata row because downstream alerting treats those rows as real
// devices.
var ErrBlankDeviceID = errors.New("blank device_id")

func normalizeRequiredDeviceID(deviceID string) (string, error) {
	deviceID = strings.TrimSpace(deviceID)
	if deviceID == "" {
		return "", ErrBlankDeviceID
	}
	return deviceID, nil
}
