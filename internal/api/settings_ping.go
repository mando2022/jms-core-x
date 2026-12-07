package api

import (
	"encoding/json"
	"net/http"
)

type pingSettingsReq struct {
	UseRoleIntervals *bool `json:"use_role_intervals"`
}

func (s *Server) handlePingSettings(w http.ResponseWriter, r *http.Request) {
	if PingDB == nil {
		http.Error(w, "monitoring database unavailable", http.StatusServiceUnavailable)
		return
	}
	switch r.Method {
	case http.MethodGet:
		writeJSON(w, http.StatusOK, map[string]any{
			"use_role_intervals": PingDB.GetBoolSetting("use_role_intervals", false),
		})
	case http.MethodPost:
		var req pingSettingsReq
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, "invalid_json", 400)
			return
		}
		if req.UseRoleIntervals != nil {
			if err := PingDB.SetBoolSetting("use_role_intervals", *req.UseRoleIntervals); err != nil {
				http.Error(w, "could not save role interval setting", http.StatusInternalServerError)
				return
			}
			if PingV2Global != nil && PingV2Global.Engine != nil {
				PingV2Global.Engine.LoadProfileFromDB()
			}
		}
		w.WriteHeader(http.StatusNoContent)
	default:
		w.WriteHeader(http.StatusMethodNotAllowed)
	}
}
