package api

import (
	"database/sql"
	"fmt"
	"net/http"
	"strings"
	"time"

	"discoverypro/internal/alerts"
	"discoverypro/internal/topology"
	"discoverypro/internal/trusted"
)

const topologyFreshness = 2 * time.Minute

func loadBranchOutages(db *sql.DB, health map[string]DeviceHealthMeta, now time.Time) ([]topology.BranchOutage, error) {
	// Reading these statements in one short transaction gives the inventory and
	// links one revision. Monitoring is a separate DB with time-stamped data.
	tx, err := db.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	rows, err := tx.Query(`SELECT d.mac, COALESCE(d.name,''), COALESCE(
		(SELECT MIN(m.group_id) FROM device_group_memberships m
		JOIN groups g ON g.id=m.group_id AND g.group_type='location'
		WHERE lower(m.mac)=lower(d.mac) AND lower(m.kind)='location'),'')
		FROM trusted_devices d ORDER BY d.mac`)
	if err != nil {
		return nil, err
	}
	normalized := make(map[string]DeviceHealthMeta, len(health))
	for id, h := range health {
		key := canonicalTopologyMAC(id)
		if prev, ok := normalized[key]; !ok || h.UpdatedAt.After(prev.UpdatedAt) {
			normalized[key] = h
		}
	}
	var devices []topology.BranchObservation
	for rows.Next() {
		var d topology.BranchObservation
		if err := rows.Scan(&d.MAC, &d.Name, &d.LocationID); err != nil {
			rows.Close()
			return nil, err
		}
		h := normalized[canonicalTopologyMAC(d.MAC)]
		d.State, d.ObservedAt = h.State, h.UpdatedAt
		devices = append(devices, d)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return nil, err
	}
	links, err := readManagedTopologyEdges(tx)
	if err != nil {
		return nil, err
	}
	enabled := make([]topology.DeviceTopologyEdge, 0, len(links))
	for _, l := range links {
		if l.Enabled {
			enabled = append(enabled, topology.DeviceTopologyEdge{ID: l.ID, Upstream: l.Upstream, Downstream: l.Downstream, Priority: l.Priority})
		}
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return topology.DiagnoseBranches(devices, enabled, now, topologyFreshness)
}

func (s *Server) handleTopologyBranchOutages(w http.ResponseWriter, r *http.Request) {
	db := trusted.DB()
	if db == nil {
		http.Error(w, "managed inventory unavailable", http.StatusServiceUnavailable)
		return
	}
	health, err := loadDeviceHealthMeta()
	if err != nil {
		http.Error(w, "monitoring data unavailable", http.StatusServiceUnavailable)
		return
	}
	now := time.Now().UTC()
	out, err := loadBranchOutages(db, health, now)
	if err != nil {
		http.Error(w, "could not calculate branch impact from the current topology", http.StatusServiceUnavailable)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"branches": out, "checked_at": now, "freshness_seconds": int(topologyFreshness.Seconds()),
		"monitoring_running": PingV2Global != nil && PingV2Global.Engine != nil && PingV2Global.Engine.IsRunning(),
	})
}

func annotateBranchCandidates(candidates []alerts.AlertCandidate, branches []topology.BranchOutage, policy alerts.AlertPolicies) {
	roots := map[string]bool{}
	for _, cand := range candidates {
		if cand.Kind == "device" && strings.EqualFold(cand.State, "offline") {
			ok, _, _ := alerts.EvaluateCandidate(cand, policy)
			roots[canonicalTopologyMAC(cand.EntityID)] = ok
		}
	}
	byMember := map[string]*topology.BranchOutage{}
	byLocation := map[string]*topology.BranchOutage{}
	mixedLocation := map[string]bool{}
	for i := range branches {
		b := &branches[i]
		for _, d := range b.Confirmed {
			if d.LocationID == "" {
				continue
			}
			if prev := byLocation[d.LocationID]; prev != nil && prev != b {
				mixedLocation[d.LocationID] = true
			}
			byLocation[d.LocationID] = b
		}
		if !roots[b.Root.MAC] || (!b.HasDownstream && len(b.Confirmed)+len(b.Expected) < 2) {
			continue
		}
		for _, d := range b.Confirmed {
			byMember[d.MAC] = b
		}
		// Only corroborated probable-loss descendants join the same alert. Other
		// expected devices appear in the breakdown without alerting by themselves.
		for _, d := range b.Expected {
			if d.State == "likely_offline" {
				byMember[d.MAC] = b
			}
		}
	}
	for i := range candidates {
		c := &candidates[i]
		key := c.EntityID
		if c.Kind != "device" {
			key = c.CauseDevice
		}
		b := byMember[canonicalTopologyMAC(key)]
		if b == nil && c.Kind == "location" && c.CauseDevice == "" && !mixedLocation[c.EntityID] {
			switch strings.ToUpper(c.State) {
			case "OFFLINE", "LIKELY_OFFLINE", "UNREACHABLE_UPSTREAM":
				if candidate := byLocation[c.EntityID]; candidate != nil {
					b = byMember[candidate.Root.MAC]
				}
			}
		}
		if b == nil || (c.Kind == "device" && !strings.EqualFold(c.State, "offline") && !strings.EqualFold(c.State, "likely_offline")) {
			continue
		}
		c.Branch = b
		c.CauseDevice = b.Root.MAC
		if c.Kind == "device" && canonicalTopologyMAC(c.EntityID) == b.Root.MAC {
			c.Title = "Branch outage: " + firstNonEmpty(b.Root.Name, b.Root.MAC)
			c.Message = fmt.Sprintf("%d managed devices unreachable; %d more potentially affected.", len(b.Confirmed), len(b.Expected))
		}
	}
}
