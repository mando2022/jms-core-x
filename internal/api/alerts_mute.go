package api

import (
	"encoding/json"
	"net/http"
	"time"

	"discoverypro/internal/mutes"
)

type muteReq struct {
	MAC     string `json:"mac"`
	Minutes int    `json:"minutes"`
}

type unmuteReq struct {
	MAC string `json:"mac"`
}

func (s *Server) handleMuteAlerts(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}

	var req muteReq
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "invalid json", http.StatusBadRequest)
		return
	}
	mac := mutes.NormalizeMAC(req.MAC)
	if mac == "" {
		http.Error(w, "mac required", http.StatusBadRequest)
		return
	}
	mins := req.Minutes
	if mins <= 0 {
		mins = 15
	}
	if mins > 24*60 {
		mins = 24 * 60
	}

	if PingDB == nil {
		http.Error(w, "monitoring database unavailable", http.StatusServiceUnavailable)
		return
	}

	until, err := mutes.Mute(PingDB.SQL, mac, mins, time.Now().UTC())
	if err != nil {
		http.Error(w, "mute failed", http.StatusInternalServerError)
		return
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"mac":        mac,
		"mute_until": until.Format(time.RFC3339),
	})
}

func (s *Server) handleUnmuteAlerts(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}

	var req unmuteReq
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "invalid json", http.StatusBadRequest)
		return
	}
	mac := mutes.NormalizeMAC(req.MAC)
	if mac == "" {
		http.Error(w, "mac required", http.StatusBadRequest)
		return
	}

	if PingDB == nil {
		http.Error(w, "monitoring database unavailable", http.StatusServiceUnavailable)
		return
	}

	if err := mutes.Unmute(PingDB.SQL, mac); err != nil {
		http.Error(w, "unmute failed", http.StatusInternalServerError)
		return
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"mac": mac,
		"ok":  true,
	})
}

// GET /api/alerts/mute/map
// Returns a map of mac -> mute_until (RFC3339) for currently active mutes.
func (s *Server) handleMuteMap(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}

	if PingDB == nil {
		http.Error(w, "monitoring database unavailable", http.StatusServiceUnavailable)
		return
	}

	mm, err := mutes.ActiveMuteMap(PingDB.SQL, time.Now().UTC())
	if err != nil {
		http.Error(w, "mute map failed", http.StatusInternalServerError)
		return
	}

	out := map[string]string{}
	for mac, until := range mm {
		out[mac] = until.Format(time.RFC3339)
	}

	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{"mutes": out})
}
