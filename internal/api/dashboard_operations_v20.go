package api

import (
	"database/sql"
	"encoding/json"
	"net/http"
	"time"

	"discoverypro/internal/trusted"
)

type dashboardOperationsResponse struct {
	OK                    bool   `json:"ok"`
	ActiveBatches         int    `json:"active_batches"`
	AttentionBatches      int    `json:"attention_batches"`
	InterruptedBatches    int    `json:"interrupted_batches"`
	PendingReconciliation int    `json:"pending_reconciliation"`
	ReservedDevices       int    `json:"reserved_devices"`
	ManagedDevices        int    `json:"managed_devices"`
	ControlCapableDevices int    `json:"control_capable_devices"`
	RecentActionErrors    int    `json:"recent_action_errors"`
	AutoRebootEnabled     bool   `json:"auto_reboot_enabled"`
	AutoRebootLastResult  string `json:"auto_reboot_last_result,omitempty"`
	AutoRebootLastBatchID string `json:"auto_reboot_last_batch_id,omitempty"`
	UpdatedAt             string `json:"updated_at"`
}

func dashboardAutoRebootSummary(policy autoRebootPolicy) (enabled bool, lastResult, lastBatchID string) {
	latestStamp := ""
	for _, schedule := range policy.Schedules {
		if schedule.Enabled {
			enabled = true
		}
		stamp := schedule.LastAttempt
		if stamp == "" {
			stamp = schedule.LastRun
		}
		if stamp == "" || stamp < latestStamp {
			continue
		}
		latestStamp = stamp
		lastResult = schedule.LastResult
		lastBatchID = schedule.LastBatchID
	}
	return enabled, lastResult, lastBatchID
}

func countDashboardOps(db *sql.DB, q string, args ...any) int {
	if db == nil {
		return 0
	}
	var n int
	if err := db.QueryRow(q, args...).Scan(&n); err != nil {
		return 0
	}
	return n
}

func (s *Server) handleDashboardOperations(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	db := trusted.DB()
	out := dashboardOperationsResponse{OK: db != nil, UpdatedAt: time.Now().UTC().Format(time.RFC3339)}
	if db != nil {
		out.ActiveBatches = countDashboardOps(db, `SELECT COUNT(*) FROM device_action_batches WHERE state IN ('pending','running','cancel_requested')`)
		out.AttentionBatches = countDashboardOps(db, `SELECT COUNT(*) FROM device_action_batches WHERE state IN ('completed_with_errors','blocked')`)
		out.InterruptedBatches = countDashboardOps(db, `SELECT COUNT(*) FROM device_action_batches WHERE state='interrupted'`)
		out.PendingReconciliation = countDashboardOps(db, `SELECT COUNT(*) FROM device_reconcile_queue`)
		out.ReservedDevices = countDashboardOps(db, `SELECT COUNT(*) FROM device_action_reservations WHERE expires_at>?`, time.Now().UTC().Format(time.RFC3339))
		out.ManagedDevices = countDashboardOps(db, `SELECT COUNT(*) FROM trusted_devices`)
		out.ControlCapableDevices = countDashboardOps(db, `SELECT COUNT(DISTINCT lower(m.mac)) FROM device_group_memberships m JOIN groups g ON g.id=m.group_id JOIN group_action_capabilities c ON c.group_id=g.id AND c.action='reboot' AND c.enabled=1 WHERE lower(g.group_type)='firmware'`)
		cutoff := time.Now().UTC().Add(-24 * time.Hour).Format(time.RFC3339)
		out.RecentActionErrors = countDashboardOps(db, `SELECT COUNT(*) FROM device_action_history WHERE requested_at>=? AND status IN ('failed','no_recovery','interrupted')`, cutoff)
		policy := loadAutoRebootPolicy()
		out.AutoRebootEnabled, out.AutoRebootLastResult, out.AutoRebootLastBatchID = dashboardAutoRebootSummary(policy)
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(out)
}
