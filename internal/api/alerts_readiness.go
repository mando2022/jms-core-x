package api

import (
	"database/sql"
	"encoding/json"
	"net/http"
	"sort"
	"strings"
	"time"

	"discoverypro/internal/alerts"
	"discoverypro/internal/topology"
	"discoverypro/internal/trusted"
)

// loadTrustedDeviceMeta builds maps used for alert policy overrides and readiness explainability.
// It is best-effort; failures return empty maps so readiness remains non-fatal.
func loadTrustedDeviceMeta(tdb *sql.DB) (map[string]string, map[string][]string) {
	roleByMAC := map[string]string{}
	groupsByMAC := map[string][]string{}
	if tdb == nil {
		return roleByMAC, groupsByMAC
	}

	// device roles (dtype)
	if rows, err := tdb.Query(`SELECT mac, COALESCE(dtype,'') FROM trusted_devices`); err == nil {
		defer rows.Close()
		for rows.Next() {
			var mac, dtype string
			if err := rows.Scan(&mac, &dtype); err != nil {
				continue
			}
			mac = strings.TrimSpace(mac)
			dtype = strings.TrimSpace(dtype)
			if mac != "" && dtype != "" {
				roleByMAC[mac] = dtype
			}
		}
	}

	// device group memberships (all kinds)
	if rows, err := tdb.Query(`SELECT mac, group_id FROM device_group_memberships`); err == nil {
		defer rows.Close()
		for rows.Next() {
			var mac, gid string
			if err := rows.Scan(&mac, &gid); err != nil {
				continue
			}
			mac = strings.TrimSpace(mac)
			gid = strings.TrimSpace(gid)
			if mac == "" || gid == "" {
				continue
			}
			groupsByMAC[mac] = append(groupsByMAC[mac], gid)
		}
	}

	return roleByMAC, groupsByMAC
}

// Alert Readiness: compute alert candidates from CURRENT (NOW) topology + ping health.
// This feature does NOT send alerts. It only exposes deterministic candidates and the rule mapping.

func (s *Server) handleAlertsReadinessRules(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	json.NewEncoder(w).Encode(map[string]any{
		"ok":                       true,
		"rules":                    alerts.DefaultRuleTable(),
		"flap_min_seconds_default": alerts.DefaultPolicies().FlapMinSeconds,
		"grouping":                 "root_cause|severity|location|impact|cause|cause_device",
	})
}

func (s *Server) handleAlertsReadinessNow(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}

	// Trusted DB is required for locations + links + memberships.
	trusted.DbMu.Lock()
	tdb := trusted.DB()
	trusted.DbMu.Unlock()
	if tdb == nil {
		json.NewEncoder(w).Encode(map[string]any{
			"ok":         true,
			"candidates": []alerts.AlertCandidate{},
			"summary":    alerts.EmptySummary(),
			"note":       "trusted_db_not_ready",
		})
		return
	}

	out, suppWaiting, suppPolicy, groups, pol, err := s.computeAlertsReadinessSnapshot(tdb)
	if err != nil {
		json.NewEncoder(w).Encode(map[string]any{"ok": false, "error": err.Error()})
		return
	}
	// Stable ordering: severity desc, then kind, then id.
	sort.Slice(out, func(i, j int) bool {
		if out[i].SeverityRank != out[j].SeverityRank {
			return out[i].SeverityRank > out[j].SeverityRank
		}
		if out[i].Kind != out[j].Kind {
			return out[i].Kind < out[j].Kind
		}
		return out[i].ID < out[j].ID
	})

	sum := alerts.Summarize(out)
	json.NewEncoder(w).Encode(map[string]any{
		"ok":                 true,
		"candidates":         out,
		"suppressed_waiting": suppWaiting,
		"suppressed_policy":  suppPolicy,
		"groups":             groups,
		"summary":            sum,
		"policies":           pol,
	})
}

// computeAlertsReadinessSnapshot computes readiness candidates and groups, matching the /now endpoint.
// This is shared by the HTTP handler and background automation.
func (s *Server) computeAlertsReadinessSnapshot(tdb *sql.DB) (out []alerts.AlertCandidate, suppWaiting []alerts.AlertCandidate, suppPolicy []alerts.AlertCandidate, groups []alerts.AlertGroup, pol alerts.AlertPolicies, err error) {
	// Build the topology snapshot (locations tree) exactly like /api/topology/locations/tree.
	locIDs, locMeta, err := loadLocationIndex()
	if err != nil {
		return nil, nil, nil, nil, pol, err
	}
	links, err := topology.ListLinks(tdb)
	if err != nil {
		return nil, nil, nil, nil, pol, err
	}
	// Validate links to avoid cycles / excessive depth.
	if err := topology.ValidateLinks(links, 4); err != nil {
		return nil, nil, nil, nil, pol, err
	}

	tree := topology.BuildLocationTree(locMeta, links)

	// Load alert policies (stored in trusted.db). If policies are missing/corrupt, defaults are used.
	pol, _ = alerts.LoadPolicies(tdb)

	// Load local device membership + health states.
	locDevices, err := loadLocationDevices(locIDs)
	if err != nil {
		return nil, nil, nil, nil, pol, err
	}
	meta, err := loadDeviceHealthMeta()
	if err != nil {
		return nil, nil, nil, nil, pol, err
	}
	now := time.Now().UTC()
	devState := map[string]string{}
	devConf := map[string]int{}
	devStateAge := map[string]int{}
	devDataAge := map[string]int{}
	for mac, m := range meta {
		if m.UpdatedAt.IsZero() || m.UpdatedAt.After(now) || now.Sub(m.UpdatedAt) > topologyFreshness {
			devState[mac] = "unknown"
			continue
		}
		devState[mac] = m.State
		if m.Confidence > 0 {
			devConf[mac] = m.Confidence
		}
		if !m.Since.IsZero() {
			devStateAge[mac] = int(time.Since(m.Since).Seconds())
		}
		if !m.UpdatedAt.IsZero() {
			devDataAge[mac] = int(time.Since(m.UpdatedAt).Seconds())
		}
	}

	// Apply deterministic inference steps to match /api/topology behavior.
	miEvidence := inferMonitoringIssue(links, devState)
	flapTransitions := inferFlapping(10*time.Minute, 3, devState)

	// Build trusted device meta for policy overrides (roles/groups) and UI.
	// Device-level alert candidates must be anchored to current Managed/Trusted
	// inventory. This prevents legacy/orphan monitoring rows from becoming phantom
	// alerts even if they survive outside the normal reconciliation path.
	trustedDeviceSet, err := loadTrustedMACSet(tdb)
	if err != nil {
		return nil, nil, nil, nil, pol, err
	}
	roleByMAC, groupsByMAC := loadTrustedDeviceMeta(tdb)
	primaryLocByMAC := map[string]string{}
	for gid, macs := range locDevices {
		for _, mac := range macs {
			if primaryLocByMAC[mac] == "" {
				primaryLocByMAC[mac] = gid
			}
		}
	}

	// Build edge-upstream map used by annotateLocationTree.
	edgeUp := map[string]map[string]*string{}
	for _, l := range links {
		if !l.Enabled {
			continue
		}
		m := edgeUp[l.FromLocationID]
		if m == nil {
			m = map[string]*string{}
			edgeUp[l.FromLocationID] = m
		}
		m[l.ToLocationID] = l.UpstreamDeviceMAC
	}
	annotateLocationTree(tree, "", "", locDevices, devState, devConf, edgeUp)

	// Compute candidates.
	var raw []alerts.AlertCandidate
	alerts.WalkLocations(tree, func(n topology.LocationNode) {
		// Prefer EffectiveStatus if present, else Status.
		st := strings.TrimSpace(n.EffectiveStatus)
		if st == "" {
			st = strings.TrimSpace(n.Status)
		}
		if st == "" {
			st = "UNKNOWN"
		}
		cause := strings.TrimSpace(n.Cause)
		if cause == "" {
			cause = "UNKNOWN"
		}
		cand := alerts.FromLocationNode(n.ID, n.Name, st, cause, strings.TrimSpace(n.CauseDeviceID), now)
		if cand != nil {
			// enrich for grouping + blast-radius perception
			cand.LocationID = n.ID
			if n.ImpactDevices > 0 {
				cand.Count = n.ImpactDevices
			} else {
				cand.Count = 1
			}
			raw = append(raw, *cand)
		}
	})

	// Optional: add device-level candidates for devices that are offline/likely/degraded/flapping/monitoring.
	for mac, st := range devState {
		if _, ok := trustedDeviceSet[strings.ToLower(strings.TrimSpace(mac))]; !ok {
			continue
		}
		if c := alerts.FromDevice(mac, st, now); c != nil {
			// enrich candidate with role/groups + freshness
			c.Role = roleByMAC[mac]
			c.GroupIDs = groupsByMAC[mac]
			c.LocationID = primaryLocByMAC[mac]
			c.StateAgeSec = devStateAge[mac]
			c.DataAgeSec = devDataAge[mac]
			// add explainability fields where available
			if st == "monitoring_issue" {
				c.Impact = "UPSTREAM"
				c.Cause = "MONITORING_ISSUE"
				c.CauseDevice = mac
				c.Count = len(miEvidence[mac])
			}
			if st == "flapping" {
				c.Impact = "LOCAL"
				c.Cause = "FLAPPING"
				c.CauseDevice = mac
				if n := flapTransitions[mac]; n > 0 {
					c.Count = n
				}
			}
			raw = append(raw, *c)
		}
	}

	if branches, branchErr := loadBranchOutages(tdb, meta, now); branchErr == nil {
		annotateBranchCandidates(raw, branches, pol)
	}

	// Apply policies, but also keep suppressed candidates with deterministic reasons so the UI can
	// explain "why zero" without guessing.
	out = make([]alerts.AlertCandidate, 0, len(raw))
	suppWaiting = make([]alerts.AlertCandidate, 0)
	suppPolicy = make([]alerts.AlertCandidate, 0)
	for _, c := range raw {
		ok, bucket, reason := alerts.EvaluateCandidate(c, pol)
		if !ok {
			c.SuppressedBucket = bucket
			c.SuppressedReason = reason
			if bucket == "waiting" {
				suppWaiting = append(suppWaiting, c)
			} else {
				suppPolicy = append(suppPolicy, c)
			}
			continue
		}
		// Ensure Count defaults to 1 for downstream grouping UI.
		if c.Count <= 0 {
			c.Count = 1
		}
		out = append(out, c)
	}

	groups = alerts.GroupByRootCause(out)
	return out, suppWaiting, suppPolicy, groups, pol, nil
}
