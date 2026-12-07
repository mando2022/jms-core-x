package api

import (
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"time"

	"discoverypro/internal/pingx"
)

type dashboardOnlinePoint struct {
	At     string `json:"at"`     // RFC3339
	Online int    `json:"online"` // count
}

type dashboardOnlineSeriesResponse struct {
	OK bool `json:"ok"`

	From    string `json:"from"`     // RFC3339
	To      string `json:"to"`       // RFC3339
	StepSec int    `json:"step_sec"` // bucket size

	TotalDevices int                    `json:"total_devices"`
	Points       []dashboardOnlinePoint `json:"points"`

	// Note is additive and intended for UI debugging.
	Note string `json:"note,omitempty"`
}

func (s *Server) handleDashboardOnlineSeries(w http.ResponseWriter, r *http.Request) {
	if !dashboardEnabled() {
		http.Error(w, "dashboard disabled", http.StatusNotFound)
		return
	}
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}

	w.Header().Set("Content-Type", "application/json")

	// Ping v2 DB is the only confirmed source of timeline (health_snapshots).
	if PingDB == nil || PingDB.SQL == nil {
		json.NewEncoder(w).Encode(dashboardOnlineSeriesResponse{OK: false, Note: "ping db unavailable"})
		return
	}

	// Query params (best-effort):
	//   hours=24 (default)
	//   step_min=5 (default)
	hours := 24
	stepMin := 5
	q := r.URL.Query()
	if v := strings.TrimSpace(q.Get("hours")); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n >= 1 && n <= 168 {
			hours = n
		}
	}
	if v := strings.TrimSpace(q.Get("step_min")); v != "" {
		if n, err := strconv.Atoi(v); err == nil {
			// clamp to keep payload reasonable
			if n < 1 {
				n = 1
			}
			if n > 60 {
				n = 60
			}
			stepMin = n
		}
	}

	step := time.Duration(stepMin) * time.Minute
	to := time.Now().UTC().Truncate(step)
	from := to.Add(-time.Duration(hours) * time.Hour).Truncate(step)

	points, totalDevices, note, err := pingx.BuildOnlineSeries(PingDB, from, to, step)
	if err != nil {
		json.NewEncoder(w).Encode(map[string]any{"ok": false, "error": err.Error()})
		return
	}

	out := dashboardOnlineSeriesResponse{
		OK:           true,
		From:         from.Format(time.RFC3339),
		To:           to.Format(time.RFC3339),
		StepSec:      int(step.Seconds()),
		TotalDevices: totalDevices,
		Points:       make([]dashboardOnlinePoint, 0, len(points)),
		Note:         note,
	}

	for _, p := range points {
		out.Points = append(out.Points, dashboardOnlinePoint{At: p.At.Format(time.RFC3339), Online: p.Online})
	}

	_ = json.NewEncoder(w).Encode(out)
}
