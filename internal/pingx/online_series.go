package pingx

import (
	"database/sql"
	"fmt"
	"sort"
	"strings"
	"time"
)

// OnlineSeriesPoint is a single bucket in the online series.
// It is intentionally minimal for dashboard sparklines.
type OnlineSeriesPoint struct {
	At     time.Time
	Online int
}

type snapshotRow struct {
	DeviceID string
	State    HealthState
	At       time.Time
}

// BuildOnlineSeries computes an online-count timeline using ping v2 persistence.
//
// Confirmed sources:
//   - device_health: provides current state + Since, used to seed state at `from` when possible.
//   - health_snapshots: per-device bucketed timeline (one row per minute bucket per device when probed).
//
// Zero-guessing note:
// If a device has no known state spanning `from` (i.e. Since > from and no snapshot yet),
// it is treated as Unknown until the first snapshot within the window.
func BuildOnlineSeries(db *DB, from, to time.Time, step time.Duration) ([]OnlineSeriesPoint, int, string, error) {
	if db == nil || db.SQL == nil {
		return nil, 0, "", fmt.Errorf("ping db is nil")
	}
	if !to.After(from) {
		return nil, 0, "", fmt.Errorf("invalid range")
	}
	if step <= 0 {
		return nil, 0, "", fmt.Errorf("invalid step")
	}

	// Load current health rows (seed states where Since <= from).
	health, err := db.GetHealthSummary()
	if err != nil {
		return nil, 0, "", err
	}
	totalDevices := len(health)

	stateByDevice := map[string]HealthState{}
	knownByFrom := 0
	for _, h := range health {
		// Seed only if we can prove the state spans the requested window start.
		if !h.Since.IsZero() && !h.Since.After(from) {
			stateByDevice[h.DeviceID] = h.State
			knownByFrom++
		}
	}

	// Load snapshots in [from, to] (inclusive).
	snaps, err := querySnapshotsRange(db.SQL, from, to)
	if err != nil {
		return nil, totalDevices, "", err
	}

	// Sort snapshots by time ascending.
	sort.Slice(snaps, func(i, j int) bool {
		if snaps[i].At.Equal(snaps[j].At) {
			return snaps[i].DeviceID < snaps[j].DeviceID
		}
		return snaps[i].At.Before(snaps[j].At)
	})

	// Build buckets.
	points := make([]OnlineSeriesPoint, 0, int(to.Sub(from)/step)+1)
	idx := 0
	for t := from; !t.After(to); t = t.Add(step) {
		// Apply all snapshots up to this bucket.
		for idx < len(snaps) && !snaps[idx].At.After(t) {
			stateByDevice[snaps[idx].DeviceID] = snaps[idx].State
			idx++
		}
		online := 0
		for _, st := range stateByDevice {
			if st == HealthOnline {
				online++
			}
		}
		points = append(points, OnlineSeriesPoint{At: t, Online: online})
	}

	note := fmt.Sprintf("seeded_from_device_health=%d/%d", knownByFrom, totalDevices)
	return points, totalDevices, note, nil
}

func querySnapshotsRange(sqlDB *sql.DB, from, to time.Time) ([]snapshotRow, error) {
	rows, err := sqlDB.Query(`
		SELECT device_id, state, at
		FROM health_snapshots
		WHERE at >= ? AND at <= ?
	`, from.UTC().Format(time.RFC3339Nano), to.UTC().Format(time.RFC3339Nano))
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := []snapshotRow{}
	for rows.Next() {
		var deviceID, stateS, atS string
		if err := rows.Scan(&deviceID, &stateS, &atS); err != nil {
			return nil, err
		}
		deviceID = strings.TrimSpace(deviceID)
		if deviceID == "" {
			continue
		}
		at, _ := time.Parse(time.RFC3339Nano, atS)
		out = append(out, snapshotRow{DeviceID: deviceID, State: HealthState(stateS), At: at})
	}
	return out, nil
}
