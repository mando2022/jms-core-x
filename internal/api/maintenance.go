package api

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"log"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"discoverypro/internal/audit"
	"discoverypro/internal/deviceactions"
	"discoverypro/internal/maintenance"
	"discoverypro/internal/topology"
	"discoverypro/internal/trusted"
	"github.com/google/uuid"
)

type supportTarget struct {
	MAC           string `json:"mac"`
	IP            string `json:"ip"`
	Name          string `json:"name"`
	Location      string `json:"location"`
	Firmware      string `json:"firmware"`
	Descendants   int    `json:"descendants"`
	TopologyKnown bool   `json:"topology_known"`
	Available     bool   `json:"available"`
	Reason        string `json:"reason"`
	Hash          string `json:"hash"`
	InventoryHash string `json:"-"`
}

func supportContext(mac string) (supportTarget, deviceactions.ActionMethod, deviceactions.EffectiveCredential, error) {
	var t supportTarget
	var m deviceactions.ActionMethod
	var cred deviceactions.EffectiveCredential
	canonical := maintenance.MAC(mac)
	if canonical == "" {
		return t, m, cred, errors.New("invalid_managed_mac")
	}
	var count int
	var stored string
	if err := trusted.DB().QueryRow(`SELECT COUNT(*),COALESCE(MIN(mac),'') FROM trusted_devices WHERE lower(replace(mac,'-',':'))=?`, canonical).Scan(&count, &stored); err != nil || count != 1 {
		return t, m, cred, errors.New("managed_identity_missing_or_ambiguous")
	}
	d, memberships, err := trusted.GetByMAC(stored)
	if err != nil || d == nil {
		return t, m, cred, errors.New("managed_device_not_found")
	}
	t.MAC = maintenance.MAC(d.MAC)
	t.IP = d.IPv4
	if ip := net.ParseIP(strings.TrimSpace(t.IP)); ip == nil || ip.To4() == nil {
		t.Reason = "A valid Managed IPv4 address is required"
		return t, m, cred, nil
	}
	t.Name = d.Name
	db := trusted.DB()
	if xs := memberships["location"]; len(xs) > 0 {
		_ = db.QueryRow(`SELECT name FROM groups WHERE id=?`, xs[0]).Scan(&t.Location)
	}
	if xs := memberships["firmware"]; len(xs) > 0 {
		_ = db.QueryRow(`SELECT name FROM groups WHERE id=?`, xs[0]).Scan(&t.Firmware)
	}
	cap, err := deviceactions.ResolveCapabilityFromFirmwareGroup(db, t.MAC, deviceactions.ActionReboot)
	if err != nil {
		t.Reason = "Configure a Firmware group with SSH Management Access first"
		return t, m, cred, nil
	}
	t.Firmware = cap.GroupName
	if !cap.Enabled {
		t.Reason = "Firmware control is disabled"
		return t, m, cred, nil
	}
	for _, candidate := range cap.Methods {
		if candidate.Enabled && candidate.Type == deviceactions.MethodSSH {
			m = candidate
			break
		}
	}
	if m.Type != "ssh" {
		t.Reason = "No enabled SSH method; adapter-only control cannot run OpenWrt diagnostics"
		return t, m, cred, nil
	}
	var summary deviceactions.CredentialSummary
	cred, summary, err = deviceactions.ResolveEffectiveCredential(db, t.MAC, cap.GroupID, deviceactions.ActionReboot)
	if err != nil {
		t.Reason = "Management credentials unavailable"
		return t, m, cred, nil
	}
	if !cred.UsernameAvailable || (m.Auth == deviceactions.AuthRequired && !cred.PasswordAvailable) {
		t.Reason = "Effective SSH credentials are incomplete"
		return t, m, cred, nil
	}
	var pin string
	_ = db.QueryRow(`SELECT host_key_sha256 FROM device_action_ssh_host_keys WHERE lower(replace(mac,'-',':'))=?`, t.MAC).Scan(&pin)
	// Fingerprint only non-secret configuration and membership metadata.
	t.Hash = maintenance.Hash(struct {
		MAC, IP, Name, FirstSeen, Pin string
		Memberships                   map[string][]string
		Capability                    deviceactions.GroupActionCapability
		Summary                       deviceactions.CredentialSummary
	}{t.MAC, t.IP, t.Name, d.FirstSeen, pin, memberships, cap, summary})
	t.Available = true
	t.InventoryHash, err = maintenance.InventoryHash(db, t.MAC)
	if err != nil {
		return t, m, cred, err
	}
	t.Reason = "Ready for user-directed SSH maintenance; no previous reboot or saved SSH fingerprint required"
	return t, m, cred, nil
}

func supportTopology(targets []supportTarget) {
	db := trusted.DB()
	rows, err := db.Query(`SELECT upstream_device_mac,downstream_device_mac FROM device_topology_links WHERE enabled=1`)
	if err != nil {
		return
	}
	edges := map[string][]string{}
	present := map[string]bool{}
	for _, t := range targets {
		present[t.MAC] = true
	}
	valid := true
	count := 0
	for rows.Next() {
		var up, down string
		if rows.Scan(&up, &down) != nil {
			valid = false
			break
		}
		up = maintenance.MAC(up)
		down = maintenance.MAC(down)
		if !present[up] || !present[down] {
			valid = false
		}
		edges[up] = append(edges[up], down)
		count++
	}
	if rows.Err() != nil {
		valid = false
	}
	rows.Close()
	macs := make([]string, 0, len(targets))
	for _, t := range targets {
		macs = append(macs, t.MAC)
	}
	if _, err := topology.PlanDeviceExecution(db, macs, topology.OrderDownstreamUpstream); err != nil {
		valid = false
	}
	for i := range targets {
		seen := map[string]bool{targets[i].MAC: true}
		q := append([]string{}, edges[targets[i].MAC]...)
		for len(q) > 0 {
			n := q[0]
			q = q[1:]
			if seen[n] {
				continue
			}
			seen[n] = true
			q = append(q, edges[n]...)
		}
		targets[i].Descendants = len(seen) - 1
		targets[i].TopologyKnown = valid && count > 0
	}
}

func (s *Server) handleMaintenanceSummary(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", 405)
		return
	}
	db := trusted.DB()
	if db == nil {
		http.Error(w, "maintenance unavailable", 503)
		return
	}
	var active, devices int
	if err := db.QueryRow(`SELECT COUNT(*),COUNT(DISTINCT mac) FROM maintenance_cases WHERE state='active'`).Scan(&active, &devices); err != nil {
		http.Error(w, "maintenance summary unavailable", 503)
		return
	}
	writeJSON(w, 200, map[string]any{"active_cases": active, "affected_devices": devices})
}

func (s *Server) handleMaintenanceOverview(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", 405)
		return
	}
	db := trusted.DB()
	if db == nil {
		http.Error(w, "maintenance unavailable", 503)
		return
	}
	cases, err := maintenance.Cases(db)
	if err != nil {
		http.Error(w, "maintenance cases unavailable", 503)
		return
	}
	jobs, err := maintenance.Jobs(db)
	if err != nil {
		http.Error(w, "maintenance jobs unavailable", 503)
		return
	}
	devices, err := trusted.GetAll()
	if err != nil {
		http.Error(w, "inventory unavailable", 503)
		return
	}
	targets := []supportTarget{}
	for _, d := range devices {
		t, _, _, e := supportContext(d.MAC)
		if e != nil {
			t = supportTarget{MAC: d.MAC, IP: d.IPv4, Name: d.Name, Reason: "Managed identity is missing, invalid or ambiguous; review inventory before maintenance"}
		}
		targets = append(targets, t)
	}
	supportTopology(targets)
	sort.Slice(targets, func(i, j int) bool { return targets[i].Name < targets[j].Name })
	active := 0
	if err = db.QueryRow(`SELECT COUNT(*) FROM maintenance_cases WHERE state='active'`).Scan(&active); err != nil {
		http.Error(w, "case summary unavailable", 503)
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true, "actor": s.actorName(r), "cases": cases, "jobs": jobs, "targets": targets, "active_cases": active, "capture_dropped": maintenance.Dropped(), "operations": maintenance.Operations(), "profiles": []map[string]any{
		{"id": "openwrt-diagnostics-v1", "name": "OpenWrt diagnostics", "available": true, "description": "User-directed read-only inspection using existing SSH credentials; no prior fingerprint enrollment required."},
		{"id": "openwrt-bridge-config-v3", "name": "OpenWrt MAC until factory reset", "available": true, "description": "Connect SSH, confirm the selected endpoint and save its Managed MAC in the validated LAN bridge configuration. No flash write or reboot."},
		{"id": "openwrt-matching-factory-mac-v2", "name": "OpenWrt permanent MAC fixation", "available": true, "description": "After SSH connection and your endpoint confirmation, requires both blank factory MAC cells and the supported NAND LAN/WAN layout. Model names do not gate repair. Complete backup and full read-back required; hardware runtime pending."},
	}})
}

func (s *Server) handleMaintenanceReview(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", 405)
		return
	}
	var req struct {
		ID string `json:"id"`
	}
	if json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&req) != nil || req.ID == "" {
		http.Error(w, "case id required", 400)
		return
	}
	res, err := trusted.DB().Exec(`UPDATE maintenance_cases SET reviewed=1 WHERE id=?`, req.ID)
	if err != nil {
		http.Error(w, "review failed", 503)
		return
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		http.Error(w, "case not found", 404)
		return
	}
	_ = audit.Emit(trusted.DB(), audit.Event{EntityType: "maintenance_case", EntityID: req.ID, Action: "reviewed", Meta: map[string]any{"actor": s.actorName(r)}})
	writeJSON(w, 200, map[string]any{"ok": true})
}

func (s *Server) handleMaintenanceEvidence(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", 405)
		return
	}
	mac := maintenance.MAC(r.URL.Query().Get("mac"))
	if mac == "" {
		http.Error(w, "valid MAC required", 400)
		return
	}
	var ip string
	_ = trusted.DB().QueryRow(`SELECT ipv4 FROM trusted_devices WHERE lower(replace(mac,'-',':'))=?`, mac).Scan(&ip)
	rows, err := trusted.DB().Query(`SELECT payload FROM maintenance_observations WHERE mac=? OR (ip<>'' AND ip=?) ORDER BY last_seen DESC LIMIT 100`, mac, ip)
	if err != nil {
		http.Error(w, "evidence unavailable", 503)
		return
	}
	defer rows.Close()
	out := []maintenance.Observation{}
	for rows.Next() {
		var raw string
		if rows.Scan(&raw) != nil {
			http.Error(w, "evidence unavailable", 503)
			return
		}
		var o maintenance.Observation
		if json.Unmarshal([]byte(raw), &o) == nil {
			out = append(out, o)
		}
	}
	if rows.Err() != nil {
		http.Error(w, "evidence unavailable", 503)
		return
	}
	writeJSON(w, 200, map[string]any{"observations": out})
}

func (s *Server) handleMaintenanceStart(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", 405)
		return
	}
	var req struct {
		MAC            string `json:"mac"`
		RequestedMAC   string `json:"requested_mac"`
		ConfirmReset   bool   `json:"confirm_factory_reset"`
		Operation      string `json:"operation"`
		Key            string `json:"request_key"`
		Hash           string `json:"expected_hash"`
		ConfirmMAC     string `json:"confirm_mac"`
		VerificationID string `json:"verification_job_id"`
		CaseID         string `json:"case_id"`
	}
	if json.NewDecoder(http.MaxBytesReader(w, r.Body, 8192)).Decode(&req) != nil || maintenance.MAC(req.MAC) == "" || req.Key == "" {
		http.Error(w, "valid MAC and request key required", 400)
		return
	}
	if !maintenance.RegisteredOperation(req.Operation) {
		http.Error(w, "unsupported maintenance operation", 400)
		return
	}
	t, method, cred, err := supportContext(req.MAC)
	if err != nil {
		http.Error(w, err.Error(), 400)
		return
	}
	if !t.Available {
		http.Error(w, t.Reason, 409)
		return
	}
	if req.Hash == "" || req.Hash != t.Hash {
		http.Error(w, "inventory_changed; refresh the plan", 409)
		return
	}
	actor := s.actorName(r)
	session := supportVerification{ID: req.VerificationID, CaseID: req.CaseID}
	if req.Operation == "verify" && req.CaseID != "" {
		var caseMAC, caseIP, kind string
		if e := trusted.DB().QueryRow(`SELECT mac,ip,kind,observed_mac FROM maintenance_cases WHERE id=?`, req.CaseID).Scan(&caseMAC, &caseIP, &kind, &session.ExpectedMAC); e != nil || maintenance.MAC(caseMAC) != t.MAC || caseIP != t.IP || kind != "identity_candidate" {
			http.Error(w, "selected case does not match this device", 409)
			return
		}
	}
	if maintenance.WritingOperation(req.Operation) {
		if maintenance.MAC(req.ConfirmMAC) != t.MAC || !maintenance.ValidWriteMAC(t.MAC) {
			http.Error(w, "confirm the valid Managed Ethernet MAC", 400)
			return
		}
		session, err = loadSupportVerification(req.VerificationID, t, actor)
		if err != nil {
			http.Error(w, err.Error(), 409)
			return
		}
		if maintenance.ManualMACOperation(req.Operation) {
			req.RequestedMAC = maintenance.MAC(req.RequestedMAC)
			if _, e := maintenance.ReplacementAddresses(req.Operation, req.RequestedMAC); e != nil {
				http.Error(w, e.Error(), 400)
				return
			}
			if session.Operation != "connect" {
				http.Error(w, "Connect SSH first for explicit manual replacement", 409)
				return
			}
			if req.Operation == "replace_g500_base_mac" && !req.ConfirmReset {
				http.Error(w, "G500 replacement requires explicit factory-reset confirmation", 400)
				return
			}
		} else if req.RequestedMAC != "" || req.ConfirmReset {
			http.Error(w, "manual MAC input is accepted only by a manual replacement operation", 400)
			return
		}
		if session.Operation != "connect" && req.Operation == "configure_bridge_mac" && !session.Probe.SoftwareEligible {
			http.Error(w, "verified device is not eligible for UCI fixation", 409)
			return
		}
		if session.Operation != "connect" && req.Operation == "configure_factory_mac" && !session.Probe.PermanentEligible {
			http.Error(w, session.Probe.PermanentReason, 409)
			return
		}
	}
	j := maintenance.Job{ID: "maintenance:" + uuid.NewString(), Actor: actor, Operation: req.Operation, MAC: t.MAC, Name: t.Name, IP: t.IP, SnapshotHash: t.Hash, InventoryHash: t.InventoryHash, CreatedAt: time.Now().UTC().Format(time.RFC3339Nano)}
	j.RequestedMAC = req.RequestedMAC
	j.RequestHash = maintenance.Hash(struct {
		MAC, Operation, VerificationID, CaseID string
		ConfirmReset                           bool
	}{req.RequestedMAC, req.Operation, req.VerificationID, req.CaseID, req.ConfirmReset})
	id, created, err := maintenance.Admit(trusted.DB(), j, req.Key)
	if err != nil {
		http.Error(w, "maintenance admission failed: "+err.Error(), 409)
		return
	}
	if created {
		go s.runMaintenance(j, method, cred, session)
	}
	writeJSON(w, http.StatusAccepted, map[string]any{"ok": true, "job_id": id, "created": created})
}

type supportVerification struct {
	ID          string
	Operation   string
	Probe       maintenance.Probe
	Fingerprint string
	ExpectedMAC string
	CaseID      string
}

func loadSupportVerification(id string, t supportTarget, actor string) (supportVerification, error) {
	session := supportVerification{ID: id}
	var raw, mac, ip, hash, jobActor, state, operation, completed string
	err := trusted.DB().QueryRow(`SELECT evidence,mac,ip,snapshot_hash,actor,state,operation,completed_at FROM maintenance_jobs WHERE id=?`, id).Scan(&raw, &mac, &ip, &hash, &jobActor, &state, &operation, &completed)
	var evidence struct {
		Probe       maintenance.Probe `json:"probe"`
		Fingerprint string            `json:"ssh_host_key_sha256"`
	}
	if err != nil || json.Unmarshal([]byte(raw), &evidence) != nil || !maintenance.VerificationFresh(completed, t.MAC, t.IP, t.Hash, actor, mac, ip, hash, jobActor, state, operation, evidence.Fingerprint, time.Now().UTC()) {
		return session, errors.New("Connect SSH first; the five-minute session must belong to your account and current device settings")
	}
	session.Probe = evidence.Probe
	if operation != "connect" && len(session.Probe.WiFiMACs) == 0 {
		return session, errors.New("Verify again to record Wi-Fi identity; older sessions cannot authorize maintenance writes")
	}
	session.Fingerprint = evidence.Fingerprint
	session.Operation = operation
	session.ExpectedMAC = evidence.Probe.CandidateMAC
	session.CaseID = evidence.Probe.CaseID
	return session, nil
}

func supportHasMAC(probe maintenance.Probe, mac string) bool {
	if mac == "" {
		return true
	}
	for _, m := range probe.InterfaceMACs {
		if maintenance.MAC(m) == maintenance.MAC(mac) {
			return true
		}
	}
	return false
}

func supportBackupPath(id string) (string, error) {
	suffix := strings.TrimPrefix(id, "maintenance:")
	parsed, err := uuid.Parse(suffix)
	if err != nil || id != "maintenance:"+parsed.String() {
		return "", errors.New("invalid backup job identifier")
	}
	return filepath.Join(filepath.Dir(resolvePingDBPath()), "maintenance-backups", parsed.String(), "factory-before.bin"), nil
}

func saveSupportBackup(id string, image []byte) error {
	path, err := supportBackupPath(id)
	if err != nil || (len(image) != maintenance.FactorySize && len(image) != maintenance.G500ConfigSize) {
		return errors.New("invalid factory backup")
	}
	if err = os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return err
	}
	file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	_, writeErr := file.Write(image)
	syncErr := file.Sync()
	closeErr := file.Close()
	if writeErr != nil || syncErr != nil || closeErr != nil {
		return errors.New("factory backup persistence failed")
	}
	saved, err := os.ReadFile(path)
	if err != nil || !bytes.Equal(saved, image) {
		return errors.New("factory backup read-back failed")
	}
	return nil
}

func (s *Server) handleMaintenanceBackup(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", 405)
		return
	}
	id := r.URL.Query().Get("job_id")
	path, err := supportBackupPath(id)
	var operation string
	if err != nil || trusted.DB().QueryRow(`SELECT operation FROM maintenance_jobs WHERE id=?`, id).Scan(&operation) != nil || (!maintenance.FactoryMACOperation(operation) && operation != "replace_g500_base_mac") {
		http.Error(w, "backup not found", 404)
		return
	}
	expectedSize := maintenance.FactorySize
	label := "factory"
	if operation == "replace_g500_base_mac" {
		expectedSize = maintenance.G500ConfigSize
		label = "g500-config"
	}
	file, err := os.ReadFile(path)
	if err != nil || len(file) != expectedSize {
		http.Error(w, "backup not found", 404)
		return
	}
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Content-Disposition", `attachment; filename="`+label+`-before-`+strings.TrimPrefix(id, "maintenance:")+`.bin"`)
	w.Header().Set("Cache-Control", "no-store")
	_, _ = w.Write(file)
}

func (s *Server) runMaintenance(j maintenance.Job, method deviceactions.ActionMethod, cred deviceactions.EffectiveCredential, approved supportVerification) {
	state, detail := "failed", "Verification did not complete"
	writeMAC := j.MAC
	if maintenance.ManualMACOperation(j.Operation) {
		writeMAC = j.RequestedMAC
	}
	flashVerified := false
	resetRequested := false
	unlockPolicy := "installed_matching_module_only; restore_if_loaded_by_this_job; no_force"
	serviceFamily := "registered_support_operation"
	if j.Operation == "replace_g500_base_mac" {
		unlockPolicy = "native_mtd_Config_write; no_module_load"
		serviceFamily = "g500_duplicate_mac_replacement"
	}
	var probe maintenance.Probe
	identity := &deviceactions.MaintenanceSSHIdentity{Fingerprint: approved.Fingerprint}
	progress := func(message string) {
		s.controlPlane.withRead(func() { _ = maintenance.SetProgress(trusted.DB(), j.ID, message) })
	}
	if j.Operation == "connect" || j.Operation == "verify" || j.Operation == "diagnose" {
		identity.Progress = progress
	}
	if j.Operation == "connect" {
		identity.Progress = func(message string) {
			if strings.HasPrefix(message, "SSH login accepted") {
				message = "SSH login accepted; testing command execution"
			}
			progress(message)
		}
	}
	backupAvailable := false
	backupSHA := ""
	defer func() {
		if recover() != nil {
			state = "unknown_result"
			detail = "Worker interrupted; verify device state before retrying"
		}
		s.controlPlane.withRead(func() {
			policy := "selected_endpoint; observed_wifi_baseline_and_session_key_checked_before_write"
			if j.Operation == "connect" || approved.Operation == "connect" {
				policy = "administrator_confirms_endpoint; no_wifi_identity_gate; session_key_bound"
			}
			if err := maintenance.Finish(trusted.DB(), j.ID, state, detail, map[string]any{"probe": probe, "ssh_host_key_sha256": identity.Fingerprint, "identity_policy": policy, "managed_mac": j.MAC, "requested_mac": j.RequestedMAC, "request_payload_hash": j.RequestHash, "flash_readback_verified": flashVerified, "factory_reset_requested": resetRequested, "inventory_identity_changed": false, "verification_job_id": approved.ID, "service_family": serviceFamily, "backup_available": backupAvailable, "backup_sha256": backupSHA, "unlock_policy": unlockPolicy, "restart_verified": false}); err != nil {
				log.Println("Maintenance completion persistence failed:", err)
			}
			_ = audit.Emit(trusted.DB(), audit.Event{EntityType: "maintenance_job", EntityID: j.ID, Action: state, Meta: map[string]any{"actor": j.Actor, "mac": j.MAC, "operation": j.Operation, "requested_mac": j.RequestedMAC}})
		})
	}()
	writingOperation := maintenance.WritingOperation(j.Operation)
	ready := false
	checkControl := func(nextState string) {
		s.controlPlane.withRead(func() {
			t, _, _, err := supportContext(j.MAC)
			if err != nil || t.Hash != j.SnapshotHash || t.IP != j.IP {
				return
			}
			if writingOperation {
				if _, err = loadSupportVerification(approved.ID, t, j.Actor); err != nil {
					return
				}
			}
			if maintenance.ManualMACOperation(j.Operation) {
				if maintenance.CheckReplacementConflicts(trusted.DB(), j.Operation, writeMAC, j.MAC, j.IP, j.ID) != nil {
					return
				}
			}
			ready = maintenance.SetState(trusted.DB(), j.ID, nextState) == nil
		})
	}
	checkControl("running")
	if !ready {
		detail = "Inventory or verification session changed before execution"
		return
	}
	// Audit runs in the worker, not before the start request acknowledgement.
	s.controlPlane.withRead(func() {
		_ = audit.Emit(trusted.DB(), audit.Event{EntityType: "maintenance_job", EntityID: j.ID, Action: "queued", Meta: map[string]any{"actor": j.Actor, "mac": j.MAC, "operation": j.Operation, "requested_mac": j.RequestedMAC}})
	})
	timeout := 90 * time.Second
	if j.Operation == "verify" || j.Operation == "diagnose" {
		timeout = 45 * time.Second
	}
	if j.Operation == "connect" || j.Operation == "reboot" {
		timeout = 20 * time.Second
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	if j.Operation == "reboot" {
		ready = false
		checkControl("writing")
		if !ready {
			detail = "Connection session expired or settings changed; no reboot sent"
			return
		}
		progress("Sending the registered SSH reboot command; no automatic retry")
		disconnected, e := deviceactions.RunUserMaintenanceReboot(ctx, trusted.DB(), j.MAC, j.IP, method, cred, identity)
		if e != nil {
			state = "unknown_result"
			detail = e.Error()
			return
		}
		state = "reboot_requested"
		detail = "SSH accepted the reboot command. Device restart and uptime reset are not yet verified."
		if disconnected {
			detail += " The SSH connection then closed as allowed by this profile."
		}
		return
	}
	command := maintenance.VerificationCommand
	if j.Operation == "diagnose" {
		command = maintenance.ProbeCommand
	}
	if j.Operation == "connect" {
		command = maintenance.ConnectionCommand
	}
	output, err := deviceactions.RunUserMaintenanceSSH(ctx, trusted.DB(), j.MAC, j.IP, method, cred, command, identity)
	if err != nil {
		detail = err.Error()
		return
	}
	if j.Operation == "connect" {
		if strings.TrimSpace(output) != "COREX_SSH_CONNECTED" {
			detail = "SSH command did not confirm the connection"
			return
		}
		state, detail = "succeeded", "SSH connected. You confirm the selected device. Choose a MAC operation; the saved Managed MAC is shown before execution."
		return
	}
	if j.Operation == "diagnose" {
		probe, err = maintenance.ParseProbe(output)
		if err != nil {
			detail = err.Error()
			return
		}
		state = "succeeded"
		detail = "Read-only diagnostic complete. " + probe.Reason
		return
	}
	if approved.Operation == "connect" {
		probe, err = maintenance.ParseManualEndpoint(output, j.IP)
	} else {
		probe, err = maintenance.ParseVerification(output, j.IP)
	}
	if err != nil {
		detail = err.Error()
		return
	}
	probe.CaseID = approved.CaseID
	probe.CandidateMAC = approved.ExpectedMAC
	if !supportHasMAC(probe, approved.ExpectedMAC) {
		probe.CaseEvidenceReason = "Earlier case interface MAC is no longer present; Wi-Fi identity is the maintenance anchor, not the changing LAN MAC"
	}
	if approved.Operation != "connect" {
		baseline, baselineErr := maintenance.WiFiBaseline(trusted.DB(), j.MAC)
		if baselineErr != nil {
			detail = "Stored Wi-Fi identity unavailable; no write sent"
			return
		}
		if len(baseline) > 0 && !maintenance.SameWiFiIdentity(probe.WiFiMACs, baseline) {
			detail = "Wi-Fi MAC identity differs from this device's previous successful verification; no write sent"
			return
		}
		if writingOperation && !maintenance.SameWiFiIdentity(probe.WiFiMACs, approved.Probe.WiFiMACs) {
			detail = "Wi-Fi MAC identity differs from the verified device; no write sent"
			return
		}
	}
	var original []byte
	if j.Operation != "configure_bridge_mac" && j.Operation != "replace_bridge_mac" && j.Operation != "replace_g500_base_mac" && maintenance.FactoryLayoutValid(probe) {
		progress("Login and device checks completed; reading the 256 KiB factory image for repair eligibility")
		readCtx := ctx
		readCancel := func() {}
		if j.Operation == "verify" {
			readCtx, readCancel = context.WithTimeout(ctx, 12*time.Second)
		}
		original, err = deviceactions.RunUserMaintenanceTransfer(readCtx, trusted.DB(), j.MAC, j.IP, method, cred, "cat /dev/mtd2ro", identity, nil)
		readCancel()
		if err != nil {
			probe.PermanentReason = "Factory image read failed; permanent fixation unavailable. " + err.Error()
			if j.Operation != "verify" {
				detail = probe.PermanentReason
				return
			}
		} else if err = maintenance.PrepareFactory(&probe, original, j.MAC); err != nil {
			probe.PermanentReason = err.Error()
			if j.Operation != "verify" {
				detail = err.Error()
				return
			}
		}
	}
	if j.Operation == "verify" {
		progress("Device and factory checks completed; recording the verification session")
		state = "succeeded"
		detail = "Verified SSH login, selected IP and Wi-Fi MAC identity; five-minute maintenance session recorded. Wi-Fi addresses are observed on the selected endpoint and will be matched before any write. " + probe.PermanentReason
		return
	}
	if !probe.SoftwareEligible || (approved.Operation != "connect" && (probe.Board != approved.Probe.Board || probe.Model != approved.Probe.Model || probe.Section != approved.Probe.Section || probe.NetworkHash != approved.Probe.NetworkHash || (j.Operation == "configure_factory_mac" && probe.FactoryHash != approved.Probe.FactoryHash))) {
		detail = "Device configuration changed since verification; verify again"
		return
	}
	wifiGuard := ""
	if approved.Operation != "connect" {
		wifiGuard, err = maintenance.WiFiWriteGuard(probe)
		if err != nil {
			detail = err.Error()
			return
		}
	}
	if j.Operation == "replace_g500_base_mac" {
		s.runG500Replacement(ctx, j, method, cred, approved, identity, &probe, writeMAC, &state, &detail, &backupAvailable, &backupSHA, &flashVerified, &resetRequested)
		return
	}
	if maintenance.FactoryMACOperation(j.Operation) {
		patcher := maintenance.PatchFactory
		if j.Operation == "replace_factory_mac" {
			patcher = maintenance.ReplaceFactory
		}
		patched, e := patcher(probe, original, writeMAC)
		if e != nil {
			detail = e.Error()
			return
		}
		if bytes.Equal(original, patched) {
			state = "succeeded"
			detail = "Factory MACs already match the requested MAC; no flash write performed"
			return
		}
		progress("Checking factory write protection and the installed matching unlock module")
		unlockCheck, e := deviceactions.RunUserMaintenanceSSH(ctx, trusted.DB(), j.MAC, j.IP, method, cred, maintenance.FactoryUnlockCheckCommand, identity)
		if e != nil {
			detail = "Factory protection check failed; no flash write sent"
			return
		}
		if strings.TrimSpace(unlockCheck) == "COREX_UNLOCK_MODULE_MISSING" {
			detail = "Factory is read-only and the matching mtd-rw module is not installed; no flash write sent"
			return
		}
		if strings.TrimSpace(unlockCheck) != "COREX_FACTORY_WRITABLE" && strings.TrimSpace(unlockCheck) != "COREX_UNLOCK_MODULE_READY" {
			detail = "Factory protection state is unknown; no flash write sent"
			return
		}
		if e = saveSupportBackup(j.ID, original); e != nil {
			detail = "Server backup could not be persisted; no flash write sent"
			return
		}
		backupAvailable = true
		backupSHA = maintenance.ImageHash(original)
		flashCommand, e := maintenance.FactoryWriteCommand(probe, maintenance.ImageHash(original), maintenance.ImageHash(patched), maintenance.Hash(j.ID))
		if e != nil {
			detail = e.Error()
			return
		}
		flashCommand = wifiGuard + flashCommand
		ready = false
		checkControl("writing")
		if !ready {
			detail = "Verification session expired or control settings changed; no flash write sent"
			return
		}
		if _, e = deviceactions.RunUserMaintenanceTransfer(ctx, trusted.DB(), j.MAC, j.IP, method, cred, flashCommand, identity, patched); e != nil {
			state = "unknown_result"
			detail = "Flash operation or protection cleanup did not return a verified result; backup is retained. Check the device result before retrying. No automatic retry or rollback."
			return
		}
		after, e := deviceactions.RunUserMaintenanceTransfer(ctx, trusted.DB(), j.MAC, j.IP, method, cred, "cat /dev/mtd2ro", identity, nil)
		if e != nil || !bytes.Equal(after, patched) {
			state = "unknown_result"
			detail = "Independent full factory read-back failed; inspect the retained backup before retrying"
			return
		}
		flashVerified = true
		if j.Operation == "replace_factory_mac" && probe.ConfiguredMAC != "" && probe.ConfiguredMAC != writeMAC {
			progress("Factory read-back passed; aligning the existing LAN MAC override")
			configCommand, e := maintenance.SoftwareCommand(probe, writeMAC)
			if e != nil {
				state = "permanent_saved_pending_configuration"
				detail = "Factory MAC saved; existing LAN override could not be aligned. Inspect configuration before reboot."
				return
			}
			if output, e := deviceactions.RunUserMaintenanceSSH(ctx, trusted.DB(), j.MAC, j.IP, method, cred, configCommand, identity); e != nil || strings.TrimSpace(output) != "COREX_CONFIGURED_OK" {
				state = "permanent_saved_pending_configuration"
				detail = "Factory MAC saved; LAN override update did not return a verified result. Inspect before reboot; no retry sent."
				return
			}
			probe.ConfiguredMAC = writeMAC
		}
		_ = maintenance.PrepareFactory(&probe, after, writeMAC)
		state = "permanent_saved_pending_reboot"
		detail = "Permanent factory base and WAN MACs saved; full image read-back matches and all other factory bytes are unchanged. Reboot and factory-reset persistence remain untested. No reboot/reset was sent."
		return
	}
	if j.Operation != "configure_bridge_mac" && j.Operation != "replace_bridge_mac" {
		detail = "No executor registered for this operation; no write sent"
		return
	}
	command, err = maintenance.SoftwareCommand(probe, writeMAC)
	if err != nil {
		detail = err.Error()
		return
	}
	command = wifiGuard + command
	ready = false
	checkControl("writing")
	if !ready {
		detail = "Verification session expired or settings changed; no UCI write sent"
		return
	}
	if _, err = deviceactions.RunUserMaintenanceSSH(ctx, trusted.DB(), j.MAC, j.IP, method, cred, command, identity); err != nil {
		state = "unknown_result"
		detail = "UCI result is unknown; verify before another attempt"
		return
	}
	output, err = deviceactions.RunUserMaintenanceSSH(ctx, trusted.DB(), j.MAC, j.IP, method, cred, maintenance.ProbeCommand, identity)
	if err != nil {
		state = "unknown_result"
		detail = "Configuration may be saved; independent verification unavailable"
		return
	}
	readback, e := maintenance.ParseProbe(output)
	if e != nil || readback.ConfiguredMAC != writeMAC {
		state = "unknown_result"
		detail = "Saved bridge MAC could not be verified"
		return
	}
	probe.ConfiguredMAC = readback.ConfiguredMAC
	state = "configured_pending_reboot"
	detail = "MAC saved on br-lan until factory reset and independently read back. Runtime application requires a separately scheduled reboot."
}

func (s *Server) maintenanceLoop() {
	ticker := time.NewTicker(10 * time.Second)
	defer ticker.Stop()
	for range ticker.C {
		s.controlPlane.withRead(func() {
			if err := maintenance.Flush(trusted.DB()); err != nil {
				log.Println("Maintenance evidence processing failed:", err)
			}
		})
	}
}

func (s *Server) handleMaintenanceJob(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", 405)
		return
	}
	id := r.URL.Query().Get("job_id")
	if _, err := supportBackupPath(id); err != nil {
		http.Error(w, "valid job ID required", 400)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	db := trusted.DB()
	if db == nil {
		http.Error(w, "maintenance unavailable", 503)
		return
	}
	j, err := maintenance.ReadJob(ctx, db, id)
	if errors.Is(err, sql.ErrNoRows) {
		http.Error(w, "job not found", 404)
		return
	}
	if err != nil {
		http.Error(w, "job status unavailable; refresh without restarting the operation", 503)
		return
	}
	writeJSON(w, 200, map[string]any{"job": j})
}

// maintenance protects the same-origin write surface even when accessed outside
// the standard frontend. Browser cross-site fetches must not enqueue SSH jobs.
func (s *Server) supportWrite(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if origin := r.Header.Get("Origin"); origin != "" {
			u, err := url.Parse(origin)
			if err != nil || !strings.EqualFold(u.Host, r.Host) || (u.Scheme != "http" && u.Scheme != "https") {
				http.Error(w, "cross-origin operation rejected", 403)
				return
			}
		}
		if strings.EqualFold(r.Header.Get("Sec-Fetch-Site"), "cross-site") {
			http.Error(w, "cross-site operation rejected", 403)
			return
		}
		next(w, r)
	}
}
