package api

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"
	_ "time/tzdata"

	"discoverypro/internal/audit"
	"discoverypro/internal/deviceactions"
	"discoverypro/internal/groups"
	corexsettings "discoverypro/internal/settings"
	"discoverypro/internal/topology"
	"discoverypro/internal/trusted"
	"github.com/google/uuid"
)

var rebootJobManagerV2 = deviceactions.NewJobManager()

type rebootCapabilityV2 struct {
	Supported           bool                                 `json:"supported"`
	Reason              string                               `json:"reason,omitempty"`
	MAC                 string                               `json:"mac"`
	IP                  string                               `json:"ip"`
	Name                string                               `json:"name,omitempty"`
	FirmwareGroupID     string                               `json:"firmware_group_id,omitempty"`
	FirmwareGroupName   string                               `json:"firmware_group_name,omitempty"`
	Capability          *deviceactions.GroupActionCapability `json:"capability,omitempty"`
	Credential          deviceactions.CredentialSummary      `json:"credential"`
	CredentialsReady    bool                                 `json:"credentials_ready"`
	ManagementTransport string                               `json:"management_transport,omitempty"`
	ActiveJob           *deviceactions.RebootJob             `json:"active_job,omitempty"`
}

type rebootPreflightItem struct {
	MAC                 string                          `json:"mac"`
	IP                  string                          `json:"ip,omitempty"`
	Name                string                          `json:"name,omitempty"`
	Ready               bool                            `json:"ready"`
	Reason              string                          `json:"reason,omitempty"`
	FirmwareGroupID     string                          `json:"firmware_group_id,omitempty"`
	FirmwareGroupName   string                          `json:"firmware_group_name,omitempty"`
	CapabilityUpdatedAt string                          `json:"capability_updated_at,omitempty"`
	MethodID            string                          `json:"method_id,omitempty"`
	MethodType          deviceactions.MethodType        `json:"method_type,omitempty"`
	Credential          deviceactions.CredentialSummary `json:"credential"`
	Depth               int                             `json:"depth"`
	Position            int                             `json:"position"`
	ParentMAC           string                          `json:"parent_mac,omitempty"`
	Ancestors           []string                        `json:"ancestors,omitempty"`
	SnapshotHash        string                          `json:"snapshot_hash,omitempty"`
}

type rebootPreflight struct {
	OrderMode string                `json:"order_mode"`
	Ready     int                   `json:"ready"`
	NotReady  int                   `json:"not_ready"`
	Items     []rebootPreflightItem `json:"items"`
}

func managedByMAC(mac string) (trusted.DeviceInfo, error) {
	key := deviceactions.CanonicalMAC(mac)
	all, err := trusted.GetAll()
	if err != nil {
		return trusted.DeviceInfo{}, err
	}
	for _, d := range all {
		if deviceactions.CanonicalMAC(d.MAC) == key {
			return d, nil
		}
	}
	return trusted.DeviceInfo{}, sql.ErrNoRows
}

func resolveRebootCapabilityV2(mac string) (rebootCapabilityV2, error) {
	d, err := managedByMAC(mac)
	if err != nil {
		return rebootCapabilityV2{}, err
	}
	out := rebootCapabilityV2{MAC: d.MAC, IP: d.IPv4, Name: d.Name}
	cap, err := deviceactions.ResolveCapabilityFromFirmwareGroup(trusted.DB(), d.MAC, deviceactions.ActionReboot)
	if err != nil {
		out.Reason = err.Error()
		return out, nil
	}
	out.Supported = true
	out.FirmwareGroupID = cap.GroupID
	out.FirmwareGroupName = cap.GroupName
	out.Capability = &cap
	cred, summary, cerr := deviceactions.ResolveEffectiveCredential(trusted.DB(), d.MAC, cap.GroupID, deviceactions.ActionReboot)
	if cerr == nil {
		out.Credential = summary
		out.CredentialsReady, out.ManagementTransport = rebootAccessSummary(cap, cred)
	}
	if j, ok := rebootJobManagerV2.ActiveForMAC(d.MAC); ok {
		out.ActiveJob = &j
	}
	return out, nil
}

func (s *Server) actorName(r *http.Request) string {
	if s.Sessions != nil {
		if sess, ok := s.Sessions.Get(r); ok {
			return sess.Username
		}
	}
	return "system"
}

func writeRebootJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

func (s *Server) handleRebootCapabilityV2(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", 405)
		return
	}
	cap, err := resolveRebootCapabilityV2(r.URL.Query().Get("mac"))
	if err != nil {
		http.Error(w, "managed device not found", 404)
		return
	}
	writeRebootJSON(w, 200, cap)
}

func (s *Server) handleSSHHostKey(w http.ResponseWriter, r *http.Request) {
	mac := r.URL.Query().Get("mac")
	if _, err := managedByMAC(mac); err != nil {
		http.Error(w, "managed device not found", 404)
		return
	}
	switch r.Method {
	case http.MethodGet:
		info, err := deviceactions.SSHHostKeyInfo(trusted.DB(), mac)
		if errors.Is(err, sql.ErrNoRows) {
			writeRebootJSON(w, 200, map[string]any{"mac": deviceactions.CanonicalMAC(mac), "pinned": false})
			return
		}
		if err != nil {
			http.Error(w, err.Error(), 500)
			return
		}
		writeRebootJSON(w, 200, map[string]any{"pinned": true, "key": info})
	case http.MethodDelete:
		if err := deviceactions.ResetSSHHostKey(trusted.DB(), mac); err != nil {
			http.Error(w, err.Error(), 500)
			return
		}
		_ = audit.Emit(trusted.DB(), audit.Event{EntityType: "device_action_ssh_host_key", EntityID: deviceactions.CanonicalMAC(mac), Action: "reset", Meta: map[string]any{"actor": s.actorName(r)}})
		w.WriteHeader(204)
	default:
		http.Error(w, "method not allowed", 405)
	}
}

// ---------- Firmware-group action capability ----------
func (s *Server) handleGroupActionCapability(w http.ResponseWriter, r *http.Request) {
	groupID := strings.TrimSpace(r.URL.Query().Get("group_id"))
	action := r.URL.Query().Get("action")
	if action == "" {
		action = deviceactions.ActionReboot
	}
	switch r.Method {
	case http.MethodGet:
		c, err := deviceactions.GetGroupCapability(trusted.DB(), groupID, action)
		if errors.Is(err, sql.ErrNoRows) {
			http.Error(w, "capability not configured", 404)
			return
		}
		if err != nil {
			http.Error(w, err.Error(), 500)
			return
		}
		writeRebootJSON(w, 200, c)
	case http.MethodPost:
		var before any
		if old, err := deviceactions.GetGroupCapability(trusted.DB(), groupID, action); err == nil {
			before = old
		}
		var c deviceactions.GroupActionCapability
		if json.NewDecoder(io.LimitReader(r.Body, 64<<10)).Decode(&c) != nil {
			http.Error(w, "invalid json", 400)
			return
		}
		if groupID != "" {
			c.GroupID = groupID
		}
		if c.Action == "" {
			c.Action = action
		}
		if err := deviceactions.SaveGroupCapability(trusted.DB(), c); err != nil {
			http.Error(w, err.Error(), 400)
			return
		}
		out, err := deviceactions.GetGroupCapability(trusted.DB(), c.GroupID, c.Action)
		if err != nil {
			http.Error(w, err.Error(), 500)
			return
		}
		_ = audit.Emit(trusted.DB(), audit.Event{EntityType: "group_action_capability", EntityID: c.GroupID, Action: "update", Before: before, After: out, Meta: map[string]any{"actor": s.actorName(r), "action": c.Action, "security_sensitive": true}})
		writeRebootJSON(w, 200, out)
	case http.MethodDelete:
		var before any
		if old, err := deviceactions.GetGroupCapability(trusted.DB(), groupID, action); err == nil {
			before = old
		}
		if err := deviceactions.DeleteGroupActionConfig(trusted.DB(), groupID, action); err != nil {
			http.Error(w, err.Error(), 500)
			return
		}
		_ = audit.Emit(trusted.DB(), audit.Event{EntityType: "group_action_capability", EntityID: groupID, Action: "delete", Before: before, Meta: map[string]any{"actor": s.actorName(r), "action": action, "security_sensitive": true}})
		w.WriteHeader(204)
	default:
		http.Error(w, "method not allowed", 405)
	}
}

func (s *Server) handleRebootPreset(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", 405)
		return
	}
	name := r.URL.Query().Get("name")
	groupID := r.URL.Query().Get("group_id")
	c, ok := deviceactions.RebootPreset(name, groupID)
	if !ok {
		http.Error(w, "unknown preset", 404)
		return
	}
	writeRebootJSON(w, 200, c)
}

type groupCredReq struct {
	GroupID      string                       `json:"group_id"`
	Action       string                       `json:"action"`
	UsernameMode deviceactions.CredentialMode `json:"username_mode"`
	Username     string                       `json:"username"`
	PasswordMode deviceactions.CredentialMode `json:"password_mode"`
	Password     *string                      `json:"password,omitempty"`
	Transport    string                       `json:"transport"`
}

func (s *Server) handleGroupActionCredentials(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodGet {
		gid := r.URL.Query().Get("group_id")
		info, err := deviceactions.ReadGroupCredentialInfo(trusted.DB(), gid, r.URL.Query().Get("action"))
		if err != nil {
			http.Error(w, "credential_read_failed: "+err.Error(), 500)
			return
		}
		writeRebootJSON(w, 200, info)
		return
	}
	if r.Method == http.MethodDelete {
		gid, action := r.URL.Query().Get("group_id"), r.URL.Query().Get("action")
		var before any
		if info, err := deviceactions.ReadGroupCredentialInfo(trusted.DB(), gid, action); err == nil {
			before = info
		}
		if err := deviceactions.DeleteGroupCredentialDefaults(trusted.DB(), gid, action); err != nil {
			http.Error(w, err.Error(), 500)
			return
		}
		_ = audit.Emit(trusted.DB(), audit.Event{EntityType: "group_action_credentials", EntityID: gid, Action: "delete", Before: before, Meta: map[string]any{"actor": s.actorName(r), "action": action, "security_sensitive": true}})
		w.WriteHeader(204)
		return
	}
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", 405)
		return
	}
	var req groupCredReq
	if json.NewDecoder(io.LimitReader(r.Body, 32<<10)).Decode(&req) != nil {
		http.Error(w, "invalid json", 400)
		return
	}
	if req.Action == "" {
		req.Action = deviceactions.ActionReboot
	}
	password := ""
	if req.Password != nil {
		password = *req.Password
	} else if req.PasswordMode == deviceactions.CredentialCustom {
		old, err := deviceactions.GetGroupCredentialDefaults(trusted.DB(), req.GroupID, req.Action)
		if err == nil && old.PasswordMode == deviceactions.CredentialCustom {
			password = old.Password
		} else {
			http.Error(w, "password value required for new custom password", 400)
			return
		}
	}
	d := deviceactions.GroupCredentialDefaults{GroupID: req.GroupID, Action: req.Action, UsernameMode: req.UsernameMode, Username: req.Username, PasswordMode: req.PasswordMode, Password: password, Transport: req.Transport}
	if err := deviceactions.SaveGroupCredentialDefaults(trusted.DB(), d); err != nil {
		http.Error(w, err.Error(), 400)
		return
	}
	_ = audit.Emit(trusted.DB(), audit.Event{EntityType: "group_action_credentials", EntityID: req.GroupID, Action: "update", Meta: map[string]any{"actor": s.actorName(r), "password_configured": req.PasswordMode == deviceactions.CredentialCustom}})
	info, ierr := deviceactions.ReadGroupCredentialInfo(trusted.DB(), req.GroupID, req.Action)
	if ierr != nil {
		http.Error(w, "credential_read_failed: "+ierr.Error(), 500)
		return
	}
	writeRebootJSON(w, 200, info)
}

type groupActionConfigReq struct {
	Capability  deviceactions.GroupActionCapability `json:"capability"`
	Credentials groupCredReq                        `json:"credentials"`
}

func (s *Server) handleGroupActionConfigAtomic(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	var req groupActionConfigReq
	if json.NewDecoder(io.LimitReader(r.Body, 96<<10)).Decode(&req) != nil {
		http.Error(w, "invalid json", http.StatusBadRequest)
		return
	}
	if req.Capability.Action == "" {
		req.Capability.Action = deviceactions.ActionReboot
	}
	if req.Credentials.Action == "" {
		req.Credentials.Action = req.Capability.Action
	}
	if strings.TrimSpace(req.Credentials.GroupID) == "" {
		req.Credentials.GroupID = req.Capability.GroupID
	}

	password := ""
	if req.Credentials.Password != nil {
		password = *req.Credentials.Password
	} else if req.Credentials.PasswordMode == deviceactions.CredentialCustom {
		old, err := deviceactions.GetGroupCredentialDefaults(trusted.DB(), req.Credentials.GroupID, req.Credentials.Action)
		if err == nil && old.PasswordMode == deviceactions.CredentialCustom {
			password = old.Password
		} else {
			http.Error(w, "password value required for new custom password", http.StatusBadRequest)
			return
		}
	}
	d := deviceactions.GroupCredentialDefaults{
		GroupID: req.Credentials.GroupID, Action: req.Credentials.Action,
		UsernameMode: req.Credentials.UsernameMode, Username: req.Credentials.Username,
		PasswordMode: req.Credentials.PasswordMode, Password: password, Transport: req.Credentials.Transport,
	}

	var beforeCap any
	if old, err := deviceactions.GetGroupCapability(trusted.DB(), req.Capability.GroupID, req.Capability.Action); err == nil {
		beforeCap = old
	}
	if err := deviceactions.SaveGroupActionConfigAtomic(trusted.DB(), req.Capability, d); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	afterCap, _ := deviceactions.GetGroupCapability(trusted.DB(), req.Capability.GroupID, req.Capability.Action)
	credInfo, _ := deviceactions.ReadGroupCredentialInfo(trusted.DB(), req.Capability.GroupID, req.Capability.Action)
	_ = audit.Emit(trusted.DB(), audit.Event{
		EntityType: "group_action_config", EntityID: req.Capability.GroupID, Action: "update",
		Before: beforeCap, After: afterCap,
		Meta: map[string]any{
			"actor": s.actorName(r), "password_configured": credInfo.PasswordAvailable,
			"atomic": true, "security_sensitive": true,
		},
	})
	writeRebootJSON(w, http.StatusOK, map[string]any{"capability": afterCap, "credentials": credInfo})
}

// ---------- Per-device credential override ----------
type deviceCredReq struct {
	MAC           string                       `json:"mac"`
	Action        string                       `json:"action"`
	UsernameMode  deviceactions.CredentialMode `json:"username_mode"`
	Username      string                       `json:"username"`
	PasswordMode  deviceactions.CredentialMode `json:"password_mode"`
	Password      *string                      `json:"password,omitempty"`
	TransportMode deviceactions.CredentialMode `json:"transport_mode"`
	Transport     string                       `json:"transport"`
}

func (s *Server) handleDeviceActionCredential(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodGet {
		mac := r.URL.Query().Get("mac")
		if _, err := managedByMAC(mac); err != nil {
			http.Error(w, "managed device not found", 404)
			return
		}
		// Return the persisted per-device override itself, not an effective reboot
		// credential. Management Access must remain editable even when Firmware or
		// a reboot capability has not been configured yet. Password material is
		// represented only by availability/empty flags and is never returned.
		info, err := deviceactions.ReadDeviceCredentialOverrideInfo(trusted.DB(), mac, deviceactions.ActionReboot)
		if err != nil {
			http.Error(w, "credential_read_failed: "+err.Error(), 500)
			return
		}
		writeRebootJSON(w, 200, info)
		return
	}
	if r.Method == http.MethodDelete {
		mac := r.URL.Query().Get("mac")
		if _, err := managedByMAC(mac); err != nil {
			http.Error(w, "managed device not found", 404)
			return
		}
		if err := deviceactions.DeleteDeviceCredentialOverride(trusted.DB(), mac, deviceactions.ActionReboot); err != nil {
			http.Error(w, err.Error(), 500)
			return
		}
		_ = audit.Emit(trusted.DB(), audit.Event{EntityType: "device_action_credential", EntityID: deviceactions.CanonicalMAC(mac), Action: "reset", Meta: map[string]any{"actor": s.actorName(r), "scope": "management_access"}})
		w.WriteHeader(204)
		return
	}
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", 405)
		return
	}
	var req deviceCredReq
	if json.NewDecoder(io.LimitReader(r.Body, 32<<10)).Decode(&req) != nil {
		http.Error(w, "invalid json", 400)
		return
	}
	if _, err := managedByMAC(req.MAC); err != nil {
		http.Error(w, "managed device not found", 404)
		return
	}
	if req.Action == "" {
		req.Action = deviceactions.ActionReboot
	}
	password := ""
	if req.Password != nil {
		password = *req.Password
	} else if req.PasswordMode == deviceactions.CredentialCustom {
		old, err := deviceactions.GetDeviceCredentialOverride(trusted.DB(), req.MAC, req.Action)
		if err == nil && old.PasswordMode == deviceactions.CredentialCustom {
			password = old.Password
		} else {
			http.Error(w, "password value required for new custom password", 400)
			return
		}
	}
	o := deviceactions.DeviceCredentialOverride{MAC: req.MAC, Action: req.Action, UsernameMode: req.UsernameMode, Username: req.Username, PasswordMode: req.PasswordMode, Password: password, TransportMode: req.TransportMode, Transport: req.Transport}
	if err := deviceactions.SaveDeviceCredentialOverride(trusted.DB(), o); err != nil {
		http.Error(w, err.Error(), 400)
		return
	}
	_ = audit.Emit(trusted.DB(), audit.Event{EntityType: "device_action_credential", EntityID: deviceactions.CanonicalMAC(req.MAC), Action: "update", Meta: map[string]any{"actor": s.actorName(r), "username_mode": req.UsernameMode, "password_mode": req.PasswordMode, "scope": "management_access"}})
	info, ierr := deviceactions.ReadDeviceCredentialOverrideInfo(trusted.DB(), req.MAC, req.Action)
	if ierr != nil {
		http.Error(w, "credential_read_failed: "+ierr.Error(), 500)
		return
	}
	writeRebootJSON(w, 200, info)
}

func methodReady(m deviceactions.ActionMethod, c deviceactions.EffectiveCredential) (bool, string) {
	if !m.Enabled {
		return false, "method disabled"
	}
	switch m.Type {
	case deviceactions.MethodSSH:
		// SSH always has a protocol username even if server auth is otherwise key/none.
		if !c.UsernameAvailable || strings.TrimSpace(c.Username) == "" {
			return false, "missing effective username"
		}
		if m.Auth == deviceactions.AuthRequired && !c.PasswordAvailable {
			return false, "missing effective password"
		}
		return true, ""
	case deviceactions.MethodAdapter:
		if m.Adapter == string(deviceactions.ProfileRealtekBoa) {
			if m.Auth == deviceactions.AuthNone || (m.Auth == deviceactions.AuthOptional && !c.UsernameAvailable && !c.PasswordAvailable) {
				return true, ""
			}
		}
		// Current built-in HTTP/REST adapters authenticate with username + password.
		if !c.UsernameAvailable || strings.TrimSpace(c.Username) == "" {
			return false, "missing effective username"
		}
		if !c.PasswordAvailable {
			return false, "missing effective password"
		}
		return true, ""
	default:
		return false, "unsupported method"
	}
}

func firstReadyMethod(cap deviceactions.GroupActionCapability, cred deviceactions.EffectiveCredential) (deviceactions.ActionMethod, string, bool) {
	var reasons []string
	for _, m := range orderedRebootMethods(cap) {
		if ok, reason := methodReady(m, cred); ok {
			return m, "", true
		} else if m.Enabled {
			reasons = append(reasons, m.ID+": "+reason)
		}
	}
	return deviceactions.ActionMethod{}, strings.Join(reasons, "; "), false
}

// Supply the shared UI with the same readiness/transport decision used by
// manual, batch and scheduled execution, rather than guessing from credentials.
func rebootAccessSummary(cap deviceactions.GroupActionCapability, cred deviceactions.EffectiveCredential) (bool, string) {
	if m, _, ok := firstReadyMethod(cap, cred); ok {
		return true, methodTransport(m, cred)
	}
	for _, m := range orderedRebootMethods(cap) {
		if m.Enabled {
			return false, methodTransport(m, cred)
		}
	}
	return false, ""
}

func preflightSnapshotHash(it rebootPreflightItem) string {
	raw := fmt.Sprintf("%s|%s|%s|%s|%s|%s|%d|%s|%s", deviceactions.CanonicalMAC(it.MAC), strings.TrimSpace(it.IP), it.FirmwareGroupID, it.CapabilityUpdatedAt, it.MethodID, it.MethodType, it.Depth, deviceactions.CanonicalMAC(it.ParentMAC), strings.Join(it.Ancestors, ","))
	sum := sha256.Sum256([]byte(raw))
	return fmt.Sprintf("%x", sum[:])
}

func buildPreflight(macs []string, mode topology.DeviceOrderMode) (rebootPreflight, error) {
	plan, err := topology.PlanDeviceExecution(trusted.DB(), macs, mode)
	if err != nil {
		return rebootPreflight{}, err
	}
	out := rebootPreflight{OrderMode: string(plan.Mode)}
	for _, step := range plan.Steps {
		item := rebootPreflightItem{MAC: step.MAC, Depth: step.Depth, Position: step.Position, ParentMAC: step.ParentMAC, Ancestors: append([]string(nil), step.Ancestors...)}
		d, derr := managedByMAC(step.MAC)
		if derr != nil {
			item.Reason = "managed device not found"
			out.NotReady++
			out.Items = append(out.Items, item)
			continue
		}
		item.IP, item.Name = d.IPv4, d.Name
		if res, rerr := deviceactions.ReservationForMAC(trusted.DB(), step.MAC); rerr == nil && strings.TrimSpace(res.OwnerID) != "" {
			item.Reason = "active_action: reserved by " + res.OwnerType
			out.NotReady++
			out.Items = append(out.Items, item)
			continue
		}
		cap, cerr := deviceactions.ResolveCapabilityFromFirmwareGroup(trusted.DB(), step.MAC, deviceactions.ActionReboot)
		if cerr != nil {
			item.Reason = cerr.Error()
			out.NotReady++
			out.Items = append(out.Items, item)
			continue
		}
		item.FirmwareGroupID, item.FirmwareGroupName, item.CapabilityUpdatedAt = cap.GroupID, cap.GroupName, cap.UpdatedAt
		cred, summary, kerr := deviceactions.ResolveEffectiveCredential(trusted.DB(), step.MAC, cap.GroupID, deviceactions.ActionReboot)
		item.Credential = summary
		if kerr != nil {
			item.Reason = kerr.Error()
			out.NotReady++
			out.Items = append(out.Items, item)
			continue
		}
		if strings.TrimSpace(item.IP) == "" {
			item.Reason = "managed device has no IPv4"
			out.NotReady++
			out.Items = append(out.Items, item)
			continue
		}
		m, reason, ok := firstReadyMethod(cap, cred)
		if !ok {
			item.Reason = reason
			out.NotReady++
			out.Items = append(out.Items, item)
			continue
		}
		item.Ready = true
		item.MethodID = m.ID
		item.MethodType = m.Type
		item.SnapshotHash = preflightSnapshotHash(item)
		out.Ready++
		out.Items = append(out.Items, item)
	}
	return out, nil
}

type preflightReq struct {
	MACs        []string              `json:"macs"`
	All         bool                  `json:"all"`
	Target      *rebootTargetSelector `json:"target,omitempty"`
	OrderMode   string                `json:"order_mode"`
	ManualOrder []string              `json:"manual_order"`
}

func resolveRequestedMACs(req preflightReq) ([]string, error) {
	sources := 0
	if req.All {
		sources++
	}
	if len(req.MACs) > 0 {
		sources++
	}
	if req.Target != nil && !req.Target.empty() {
		sources++
	}
	if sources > 1 {
		return nil, errors.New("ambiguous_reboot_target")
	}

	var macs []string
	var err error
	switch {
	case req.All:
		all, getErr := trusted.GetAll()
		if getErr != nil {
			return nil, getErr
		}
		for _, d := range all {
			macs = append(macs, d.MAC)
		}
	case req.Target != nil && !req.Target.empty():
		macs, err = resolveRebootTargetMACs(*req.Target)
		if err != nil {
			return nil, err
		}
	default:
		macs = append([]string(nil), req.MACs...)
	}
	if req.OrderMode == string(topology.OrderManual) && len(req.ManualOrder) > 0 {
		macs = reorderRequestedMACs(macs, req.ManualOrder)
	}
	return macs, nil
}

func (s *Server) handleRebootPreflight(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", 405)
		return
	}
	var req preflightReq
	if json.NewDecoder(io.LimitReader(r.Body, 128<<10)).Decode(&req) != nil {
		http.Error(w, "invalid json", 400)
		return
	}
	mode := topology.DeviceOrderMode(req.OrderMode)
	if mode == "" {
		mode = topology.OrderDownstreamUpstream
	}
	macs, err := resolveRequestedMACs(req)
	if err != nil {
		http.Error(w, err.Error(), 409)
		return
	}
	pf, err := buildPreflight(macs, mode)
	if err != nil {
		http.Error(w, err.Error(), 409)
		return
	}
	writeRebootJSON(w, 200, pf)
}

// ---------- action execution ----------
type rebootStartV2Req struct {
	MAC                string  `json:"mac"`
	Username           *string `json:"username,omitempty"`
	Password           *string `json:"password,omitempty"`
	Transport          *string `json:"transport,omitempty"`
	SaveCredential     bool    `json:"save_credential"`
	BatchID            string  `json:"batch_id"`
	ApprovedIP         string  `json:"-"`
	ApprovedMethodID   string  `json:"-"`
	ApprovedMethodType string  `json:"-"`
}

func applyOneTimeCredential(base deviceactions.EffectiveCredential, o *rebootStartV2Req) deviceactions.EffectiveCredential {
	if o == nil {
		return base
	}
	if o.Username != nil {
		base.Username = *o.Username
		base.UsernameAvailable = true
		base.UsernameSource = "one_time"
	}
	if o.Password != nil {
		base.Password = *o.Password
		base.PasswordAvailable = true
		base.PasswordEmpty = *o.Password == ""
		base.PasswordSource = "one_time"
	}
	if o.Transport != nil {
		base.Transport = *o.Transport
		base.TransportSource = "one_time"
	}
	return base
}

func methodTransport(m deviceactions.ActionMethod, cred deviceactions.EffectiveCredential) string {
	if cred.TransportSource != "default" && strings.TrimSpace(cred.Transport) != "" {
		return cred.Transport
	}
	if strings.TrimSpace(m.Transport) != "" {
		return m.Transport
	}
	if strings.TrimSpace(cred.Transport) != "" {
		return cred.Transport
	}
	return "https"
}

func methodProfile(m deviceactions.ActionMethod) deviceactions.Profile {
	if m.Type == deviceactions.MethodAdapter {
		return deviceactions.Profile(m.Adapter)
	}
	return deviceactions.Profile("ssh")
}

func executeRebootMethod(ctx context.Context, mac, ip string, cap deviceactions.GroupActionCapability, cred deviceactions.EffectiveCredential) (deviceactions.ActionMethod, string, string, error) {
	var last error
	for _, m := range orderedRebootMethods(cap) {
		if ok, _ := methodReady(m, cred); !ok {
			continue
		}
		if m.Type == deviceactions.MethodSSH {
			_, err := deviceactions.RunSSHCommand(ctx, trusted.DB(), mac, ip, m, cred)
			if err == nil {
				return m, "ssh", "ssh", nil
			}
			last = err
			if deviceactions.IsAuthError(err) || deviceactions.IsSecurityError(err) || deviceactions.IsOutcomeUnknown(err) {
				return m, "ssh", "ssh", err
			}
			continue
		}
		p := deviceactions.Profile(m.Adapter)
		family := deviceactions.FamilyForProfile(p)
		tr := methodTransport(m, cred)
		res, err := deviceactions.Reboot(ctx, deviceactions.RebootRequest{IP: ip, Family: family, Username: cred.Username, Password: cred.Password, Auth: m.Auth, Scheme: deviceactions.Scheme(tr), DB: trusted.DB(), MAC: mac})
		if err == nil {
			return m, res.Adapter, res.Scheme, nil
		}
		last = err
		if deviceactions.IsAuthError(err) || deviceactions.IsSecurityError(err) || deviceactions.IsOutcomeUnknown(err) {
			return m, string(p), tr, err
		}
	}
	if last == nil {
		last = errors.New("no executable reboot method")
	}
	return deviceactions.ActionMethod{}, "", "", last
}

func executeSpecificRebootMethod(ctx context.Context, mac, ip string, m deviceactions.ActionMethod, cred deviceactions.EffectiveCredential) (deviceactions.ActionMethod, string, string, error) {
	if ok, why := methodReady(m, cred); !ok {
		return m, "", "", errors.New("approved method not ready: " + why)
	}
	if m.Type == deviceactions.MethodSSH {
		_, err := deviceactions.RunSSHCommand(ctx, trusted.DB(), mac, ip, m, cred)
		return m, "ssh", "ssh", err
	}
	if m.Type == deviceactions.MethodAdapter {
		p := deviceactions.Profile(m.Adapter)
		tr := methodTransport(m, cred)
		res, err := deviceactions.Reboot(ctx, deviceactions.RebootRequest{IP: ip, Family: deviceactions.FamilyForProfile(p), Username: cred.Username, Password: cred.Password, Auth: m.Auth, Scheme: deviceactions.Scheme(tr), DB: trusted.DB(), MAC: mac})
		if err != nil {
			return m, string(p), tr, err
		}
		return m, res.Adapter, res.Scheme, nil
	}
	return m, "", "", errors.New("unsupported approved method")
}

func uptimeForMethod(ctx context.Context, mac, ip string, m deviceactions.ActionMethod, cred deviceactions.EffectiveCredential) (int64, bool, error) {
	select {
	case managementReadBudget <- struct{}{}:
		defer func() { <-managementReadBudget }()
	case <-ctx.Done():
		return 0, false, ctx.Err()
	}
	if m.Type == deviceactions.MethodSSH {
		return deviceactions.SSHUptime(ctx, trusted.DB(), mac, ip, m, cred)
	}
	p := deviceactions.Profile(m.Adapter)
	return deviceactions.Uptime(ctx, deviceactions.RebootRequest{IP: ip, Family: deviceactions.FamilyForProfile(p), Username: cred.Username, Password: cred.Password, Auth: m.Auth, Scheme: deviceactions.Scheme(methodTransport(m, cred)), DB: trusted.DB(), MAC: mac})
}

func uptimeAcrossMethods(mac, ip string, cap deviceactions.GroupActionCapability, cred deviceactions.EffectiveCredential) (int64, bool, string, error) {
	return uptimeAcrossMethodsContext(context.Background(), mac, ip, cap, cred)
}

func uptimeAcrossMethodsContext(parent context.Context, mac, ip string, cap deviceactions.GroupActionCapability, cred deviceactions.EffectiveCredential) (int64, bool, string, error) {
	var last error
	for _, m := range orderedRebootMethods(cap) {
		if parent.Err() != nil {
			return 0, false, "", parent.Err()
		}
		if ok, _ := methodReady(m, cred); !ok {
			continue
		}
		ctx, cancel := context.WithTimeout(parent, 7*time.Second)
		up, supported, err := uptimeForMethod(ctx, mac, ip, m, cred)
		cancel()
		if err == nil && supported {
			return up, true, m.ID, nil
		}
		if err != nil {
			last = err
			if deviceactions.IsAuthError(err) || deviceactions.IsSecurityError(err) {
				return 0, false, m.ID, err
			}
		}
	}
	return 0, false, "", last
}

func saveOneTimeOverride(mac string, req *rebootStartV2Req) error {
	if req == nil || !req.SaveCredential {
		return nil
	}
	old, err := deviceactions.GetDeviceCredentialOverride(trusted.DB(), mac, deviceactions.ActionReboot)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	if errors.Is(err, sql.ErrNoRows) {
		old = deviceactions.DeviceCredentialOverride{MAC: mac, Action: deviceactions.ActionReboot, UsernameMode: deviceactions.CredentialInherit, PasswordMode: deviceactions.CredentialInherit, TransportMode: deviceactions.CredentialInherit}
	}
	if req.Username != nil {
		old.UsernameMode = deviceactions.CredentialCustom
		old.Username = *req.Username
	}
	if req.Password != nil {
		old.PasswordMode = deviceactions.CredentialCustom
		old.Password = *req.Password
	}
	if req.Transport != nil {
		old.TransportMode = deviceactions.CredentialCustom
		old.Transport = *req.Transport
	}
	return deviceactions.SaveDeviceCredentialOverride(trusted.DB(), old)
}

// Only a possibly delivered Realtek POST can enter verification without an
// acknowledgement. Authentication/security and pre-dispatch failures stay errors.
func realtekUncertainDispatch(m deviceactions.ActionMethod, err error) bool {
	return deviceactions.IsOutcomeUnknown(err)
}

func (s *Server) startManagedReboot(mac, actor string, override *rebootStartV2Req) (deviceactions.RebootJob, int, error) {
	capView, err := resolveRebootCapabilityV2(mac)
	if err != nil {
		return deviceactions.RebootJob{}, 404, err
	}
	if !capView.Supported || capView.Capability == nil {
		return deviceactions.RebootJob{}, 409, errors.New(capView.Reason)
	}
	if strings.TrimSpace(capView.IP) == "" {
		return deviceactions.RebootJob{}, 409, errors.New("managed device has no IPv4")
	}
	cap := *capView.Capability
	cred, _, err := deviceactions.ResolveEffectiveCredential(trusted.DB(), capView.MAC, cap.GroupID, deviceactions.ActionReboot)
	if err != nil {
		return deviceactions.RebootJob{}, 500, err
	}
	cred = applyOneTimeCredential(cred, override)
	first := deviceactions.ActionMethod{}
	if override != nil && strings.TrimSpace(override.ApprovedIP) != "" && strings.TrimSpace(override.ApprovedIP) != strings.TrimSpace(capView.IP) {
		return deviceactions.RebootJob{}, 409, errors.New("configuration_changed: managed IP changed")
	}
	if override != nil && strings.TrimSpace(override.ApprovedMethodID) != "" {
		for _, m := range orderedRebootMethods(cap) {
			if m.ID == override.ApprovedMethodID && (override.ApprovedMethodType == "" || string(m.Type) == override.ApprovedMethodType) {
				first = m
				break
			}
		}
		if first.ID == "" {
			return deviceactions.RebootJob{}, 409, errors.New("configuration_changed: approved method no longer exists")
		}
		if ok, why := methodReady(first, cred); !ok {
			return deviceactions.RebootJob{}, 409, errors.New("configuration_changed: approved method no longer ready: " + why)
		}
	} else {
		var reason string
		var ok bool
		first, reason, ok = firstReadyMethod(cap, cred)
		if !ok {
			return deviceactions.RebootJob{}, 428, errors.New("credentials_or_method_required: " + reason)
		}
	}

	batchID := ""
	if override != nil {
		batchID = strings.TrimSpace(override.BatchID)
	}
	reservationOwner := batchID
	jobID := ""
	if batchID != "" {
		r, rerr := deviceactions.ReservationForMAC(trusted.DB(), capView.MAC)
		if rerr != nil || r.OwnerID != batchID {
			return deviceactions.RebootJob{}, 409, errors.New("device is not reserved for this batch")
		}
	} else {
		if recent, _ := deviceactions.RecentNonTerminalSingle(trusted.DB(), capView.MAC, 10*time.Minute); recent {
			return deviceactions.RebootJob{}, 409, errors.New("recent interrupted action requires a short safety check before retry")
		}
		jobID = deviceactions.NewExternalJobID()
		reservationOwner = jobID
		if err := deviceactions.ReservePlan(trusted.DB(), "single", reservationOwner, deviceactions.ActionReboot, []string{capView.MAC}, 12*time.Minute); err != nil {
			return deviceactions.RebootJob{}, 409, err
		}
	}

	profile := methodProfile(first)
	family := deviceactions.FamilyForProfile(deviceactions.Profile(first.Adapter))
	job, created := rebootJobManagerV2.CreateWithID(jobID, capView.MAC, capView.IP, family, profile, actor)
	if !created {
		if batchID == "" {
			_ = deviceactions.ReleaseReservations(trusted.DB(), reservationOwner)
		}
		return job, 409, errors.New("reboot already in progress")
	}
	job, _ = rebootJobManagerV2.Update(job.ID, func(j *deviceactions.RebootJob) {
		j.FirmwareGroupID = cap.GroupID
		j.FirmwareGroupName = cap.GroupName
		j.BatchID = batchID
	})

	pre, preOK, _, _ := uptimeAcrossMethods(capView.MAC, capView.IP, cap, cred)
	if preOK {
		v := pre
		job, _ = rebootJobManagerV2.Update(job.ID, func(j *deviceactions.RebootJob) { j.PreUptimeSec = &v; j.PreUptimeAt = time.Now().UTC() })
	}
	h := deviceactions.HistoryRow{
		MAC: capView.MAC, Action: "reboot", Profile: string(profile), MethodID: first.ID, MethodType: string(first.Type),
		Transport: methodTransport(first, cred), RequestedBy: actor, Status: "sending", BatchID: job.BatchID,
		DeviceName: capView.Name, IPAtRequest: capView.IP, FirmwareGroupID: cap.GroupID, FirmwareGroupName: cap.GroupName, CapabilityUpdatedAt: cap.UpdatedAt,
	}
	if preOK {
		h.PreUptimeSec = &pre
	}
	if err := deviceactions.InsertHistory(trusted.DB(), &h); err != nil {
		job, _ = rebootJobManagerV2.Update(job.ID, func(j *deviceactions.RebootJob) {
			j.State = deviceactions.JobFailed
			j.Message = "action history could not be persisted: " + err.Error()
		})
		if batchID == "" {
			_ = deviceactions.ReleaseReservations(trusted.DB(), reservationOwner)
		}
		return job, 500, errors.New("action intent could not be persisted; reboot not sent")
	}
	job, _ = rebootJobManagerV2.Update(job.ID, func(j *deviceactions.RebootJob) { j.HistoryID = h.ID })

	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
	var selected deviceactions.ActionMethod
	var adapter, scheme string
	var actErr error
	currentDev, guardErr := managedByMAC(capView.MAC)
	currentCap, capErr := deviceactions.ResolveCapabilityFromFirmwareGroup(trusted.DB(), capView.MAC, deviceactions.ActionReboot)
	if guardErr != nil || currentDev.IPv4 != capView.IP || capErr != nil || currentCap.GroupID != cap.GroupID || currentCap.UpdatedAt != cap.UpdatedAt {
		actErr = errors.New("configuration_changed: endpoint or firmware changed before dispatch")
	} else {
		freshCred, _, e := deviceactions.ResolveEffectiveCredential(trusted.DB(), capView.MAC, cap.GroupID, deviceactions.ActionReboot)
		if e != nil {
			actErr = errors.New("effective credential could not be read before dispatch")
		} else {
			cred = applyOneTimeCredential(freshCred, override)
		}
		if actErr == nil && batchID != "" {
			batch, e := deviceactions.GetBatch(trusted.DB(), batchID)
			if e != nil || batch.CancelRequested {
				actErr = errors.New("batch cancelled or unavailable before dispatch")
			} else {
				raw, _ := json.Marshal(batch.Options["target"])
				var target rebootTargetSelector
				_ = json.Unmarshal(raw, &target)
				if !target.empty() && !matchDeviceToRebootTarget(currentDev, target) {
					actErr = errors.New("scope_changed: device left approved group scope")
				}
			}
		}
		if actErr == nil {
			selected, adapter, scheme, actErr = executeRebootMethod(ctx, capView.MAC, capView.IP, cap, cred)
		}
	}

	cancel()
	uncertain := realtekUncertainDispatch(selected, actErr)
	if actErr != nil && !uncertain {
		recordAccessFailure(capView.MAC, actErr)
		job, _ = rebootJobManagerV2.Update(job.ID, func(j *deviceactions.RebootJob) {
			j.State = deviceactions.JobFailed
			j.Message = actErr.Error()
			j.MethodID = selected.ID
			j.MethodType = selected.Type
		})
		h.Status = "failed"
		h.Detail = actErr.Error()
		h.CompletedAt = time.Now().UTC().Format(time.RFC3339)
		_ = deviceactions.UpdateHistory(trusted.DB(), h)
		if batchID == "" {
			_ = deviceactions.ReleaseReservations(trusted.DB(), reservationOwner)
		}
		_ = audit.Emit(trusted.DB(), audit.Event{EntityType: "device_action", EntityID: capView.MAC, Action: "reboot_failed", After: job, Meta: map[string]any{"actor": actor, "firmware_group": cap.GroupName, "error": actErr.Error()}})
		return job, 502, actErr
	}

	h.Profile = string(methodProfile(selected))
	h.MethodID = selected.ID
	h.MethodType = string(selected.Type)
	h.Transport = scheme
	h.Status = string(deviceactions.JobWaitingDown)
	dispatchMessage := "command accepted; verifying reboot"
	if uncertain {
		dispatchMessage = "Reboot request may have been delivered; verifying recovery without resending: " + actErr.Error()
	}
	h.Detail = dispatchMessage
	_ = deviceactions.UpdateHistory(trusted.DB(), h)
	job, _ = rebootJobManagerV2.Update(job.ID, func(j *deviceactions.RebootJob) {
		j.State = deviceactions.JobWaitingDown
		j.Adapter = adapter
		j.Scheme = scheme
		j.MethodID = selected.ID
		j.MethodType = selected.Type
		j.Profile = methodProfile(selected)
		j.Family = deviceactions.FamilyForProfile(deviceactions.Profile(selected.Adapter))
		j.Message = dispatchMessage
		if uncertain {
			j.Verification = "dispatch_uncertain"
		}
	})
	if err := saveOneTimeOverride(capView.MAC, override); err != nil {
		_ = audit.Emit(trusted.DB(), audit.Event{EntityType: "device_action_credential", EntityID: capView.MAC, Action: "save_failed", Meta: map[string]any{"actor": actor, "error": err.Error()}})
	}
	_ = audit.Emit(trusted.DB(), audit.Event{EntityType: "device_action", EntityID: capView.MAC, Action: "reboot_requested", After: job, Meta: map[string]any{"actor": actor, "firmware_group": cap.GroupName, "method": selected.ID, "method_type": selected.Type, "adapter": adapter, "transport": scheme}})
	go s.verifyManagedReboot(job.ID, cap, selected, cred)
	cred.Password = ""
	return job, 200, nil
}

func (s *Server) handleRebootStartV2(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", 405)
		return
	}
	var req rebootStartV2Req
	if json.NewDecoder(io.LimitReader(r.Body, 32<<10)).Decode(&req) != nil {
		http.Error(w, "invalid json", 400)
		return
	}
	job, code, err := s.startManagedReboot(req.MAC, s.actorName(r), &req)
	if err != nil {
		writeRebootJSON(w, code, map[string]any{"error": err.Error(), "job": job})
		return
	}
	writeRebootJSON(w, 200, job)
}

func methodReachable(ip string, m deviceactions.ActionMethod, cred deviceactions.EffectiveCredential) bool {
	ports := []int{}
	if m.Type == deviceactions.MethodSSH {
		p := m.SSHPort
		if p == 0 {
			p = 22
		}
		ports = []int{p}
	} else {
		tr := methodTransport(m, cred)
		if tr == "http" {
			ports = []int{80}
		} else if tr == "auto" {
			ports = []int{443, 80}
		} else {
			ports = []int{443}
		}
	}
	for _, p := range ports {
		c, err := net.DialTimeout("tcp", net.JoinHostPort(ip, strconv.Itoa(p)), 1200*time.Millisecond)
		if err == nil {
			_ = c.Close()
			return true
		}
	}
	return false
}

func monitoringReachable(mac string) (known, up bool) {
	if PingV2Global == nil || PingV2Global.Engine == nil {
		return false, false
	}
	d, ok := PingV2Global.Engine.LookupDevice(mac)
	if !ok {
		_, _ = PingV2Global.refreshFromTrusted()
		d, ok = PingV2Global.Engine.LookupDevice(mac)
	}
	if !ok {
		return false, false
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_, success, _, errStr := PingV2Global.Engine.ExecuteManagedProbe(ctx, d)
	if success {
		return true, true
	}
	e := strings.ToLower(strings.TrimSpace(errStr))
	if strings.Contains(e, "no probe") || strings.Contains(e, "cancel") || strings.Contains(e, "rate") {
		return false, false
	}
	return true, false
}

func containsVerification(vs []string, want string) bool {
	for _, v := range vs {
		if strings.EqualFold(v, want) {
			return true
		}
	}
	return false
}

func (s *Server) verifyManagedReboot(jobID string, cap deviceactions.GroupActionCapability, m deviceactions.ActionMethod, cred deviceactions.EffectiveCredential) {
	runtime := rebootVerificationRuntime{
		now: time.Now, pause: time.Sleep, finish: s.finishRebootHistory,
		uptime: func() (int64, bool, error) {
			job, ok := rebootJobManagerV2.Get(jobID)
			if !ok {
				return 0, false, errors.New("job unavailable")
			}
			currentCap, e := deviceactions.ResolveCapabilityFromFirmwareGroup(trusted.DB(), job.MAC, deviceactions.ActionReboot)
			if e != nil {
				return 0, false, e
			}
			currentCred, _, e := deviceactions.ResolveEffectiveCredential(trusted.DB(), job.MAC, currentCap.GroupID, deviceactions.ActionReboot)
			if e != nil {
				return 0, false, e
			}
			currentDev, e := managedByMAC(job.MAC)
			if e != nil || currentDev.IPv4 != job.IP {
				return 0, false, errors.New("device endpoint changed")
			}
			v, supported, _, err := uptimeAcrossMethods(job.MAC, job.IP, currentCap, currentCred)
			if err == nil && supported {
				persistUptimeMeasurement(job.MAC, job.IP, v)
			}
			return v, supported, err
		},
		reachability: func() (bool, bool) {
			job, ok := rebootJobManagerV2.Get(jobID)
			if !ok {
				return false, false
			}
			known, reachable := false, false
			if containsVerification(cap.Verification, "monitoring") {
				known, reachable = monitoringReachable(job.MAC)
			}
			if !known && containsVerification(cap.Verification, "management") {
				return true, methodReachable(job.IP, m, cred)
			}
			return known, reachable
		},
	}
	s.verifyManagedRebootWithRuntime(jobID, cap, m, runtime)
}

func (s *Server) verifyManagedRebootWithRuntime(jobID string, cap deviceactions.GroupActionCapability, m deviceactions.ActionMethod, runtime rebootVerificationRuntime) {
	verification := cap.Verification
	job, ok := rebootJobManagerV2.Get(jobID)
	if !ok {
		return
	}
	dispatchUncertain := job.Verification == "dispatch_uncertain"
	started := runtime.now()
	downSeen := false
	downCount, upCount := 0, 0
	deadline := runtime.now().Add(5 * time.Minute)
	wantsUptime := containsVerification(verification, "uptime") || (m.Type == deviceactions.MethodAdapter && m.Adapter == string(deviceactions.ProfileRealtekBoa))
	var recovery rebootRecoveryGrace
	lastUptimeReason := "uptime baseline unavailable"
	for runtime.now().Before(deadline) {
		var uptimeOK bool
		var post int64
		if wantsUptime {
			var uptimeErr error
			post, uptimeOK, uptimeErr = runtime.uptime()
			lastUptimeReason = rebootUptimeReason(uptimeOK, uptimeErr, job.PreUptimeSec != nil)
			if uptimeOK {
				v := post
				_, _ = rebootJobManagerV2.Update(jobID, func(j *deviceactions.RebootJob) { j.PostUptimeSec = &v })
			}
			if uptimeOK && job.PreUptimeSec != nil {
				baselineAt := started
				if !job.PreUptimeAt.IsZero() {
					baselineAt = job.PreUptimeAt
				}
				elapsed := int64(runtime.now().Sub(baselineAt).Seconds())
				if uptimeReset(*job.PreUptimeSec, post, elapsed) {
					now := runtime.now().UTC()
					v := post
					final, _ := rebootJobManagerV2.Update(jobID, func(j *deviceactions.RebootJob) {
						j.State = deviceactions.JobVerified
						j.UpAt = &now
						j.Verification = "uptime_reset"
						j.PostUptimeSec = &v
						j.Message = "verified by device uptime reset"
					})
					runtime.finish(final)
					return
				}
			}
		}
		known, reachable := runtime.reachability()
		if known {
			if !reachable {
				downCount++
				upCount = 0
				if downCount >= 2 && !downSeen {
					downSeen = true
					now := runtime.now().UTC()
					_, _ = rebootJobManagerV2.Update(jobID, func(j *deviceactions.RebootJob) {
						j.State = deviceactions.JobWaitingUp
						j.DownAt = &now
						j.Message = "device became unreachable; waiting for recovery"
					})
				}
			} else if downSeen {
				downCount = 0
				upCount++
				if upCount >= 2 {
					if recovery.Wait(runtime.now(), wantsUptime && job.PreUptimeSec != nil) {
						now := runtime.now().UTC()
						_, _ = rebootJobManagerV2.Update(jobID, func(j *deviceactions.RebootJob) {
							j.State = deviceactions.JobWaitingUp
							j.UpAt = &now
							j.Message = "device recovered; waiting for uptime confirmation: " + lastUptimeReason
						})
						runtime.pause(3 * time.Second)
						continue
					}
					now := runtime.now().UTC()
					final, _ := rebootJobManagerV2.Update(jobID, func(j *deviceactions.RebootJob) {
						// Reachability recovery is operationally sufficient to continue an
						// automation branch, but it is not proof that a reboot occurred.
						j.State = deviceactions.JobAcceptedUnverified
						j.UpAt = &now
						j.Verification = "reachability_cycle_observed"
						j.Message = "device recovered after a down/up cycle; reboot not proven by uptime: " + lastUptimeReason
						if uptimeOK {
							v := post
							j.PostUptimeSec = &v
						}
					})
					runtime.finish(final)
					return
				}
			} else {
				downCount = 0
			}
		} else {
			downCount, upCount = 0, 0
		}
		runtime.pause(3 * time.Second)
	}
	final, _ := rebootJobManagerV2.Update(jobID, func(j *deviceactions.RebootJob) {
		if downSeen && upCount >= 2 {
			j.State = deviceactions.JobAcceptedUnverified
			j.Verification = "reachability_cycle_observed"
			j.Message = "device recovered; verification deadline reached: " + lastUptimeReason
		} else if downSeen {
			j.State = deviceactions.JobNoRecovery
			j.Verification = "down_no_recovery"
			j.Message = "device went down but did not recover before verification timeout"
		} else {
			j.State = deviceactions.JobAcceptedUnverified
			j.Verification = "unverified"
			j.Message = "command accepted but reboot could not be verified"
			if dispatchUncertain {
				j.Message = "Reboot request outcome remained uncertain; reboot could not be verified; request was not resent"
			}
		}
	})
	runtime.finish(final)
}

func (s *Server) finishRebootHistory(job deviceactions.RebootJob) {
	rows, persistErr := deviceactions.ListHistory(trusted.DB(), job.MAC, 100)
	var h *deviceactions.HistoryRow
	for i := range rows {
		if rows[i].ID == job.HistoryID {
			h = &rows[i]
			break
		}
	}
	if h != nil {
		h.Status = string(job.State)
		h.Verification = job.Verification
		h.PreUptimeSec = job.PreUptimeSec
		h.PostUptimeSec = job.PostUptimeSec
		h.Detail = job.Message
		h.CompletedAt = time.Now().UTC().Format(time.RFC3339)
		persistErr = deviceactions.UpdateHistory(trusted.DB(), *h)
	}
	if h == nil && persistErr == nil {
		persistErr = errors.New("action history unavailable")
	}
	if persistErr != nil {
		job, _ = rebootJobManagerV2.Update(job.ID, func(j *deviceactions.RebootJob) {
			j.State = deviceactions.JobInterrupted
			j.Verification = "persistence_failed"
			j.Message = "Reboot observation could not be persisted; no command was resent"
		})
	}
	action := "reboot_unverified"
	if job.State == deviceactions.JobVerified {
		action = "reboot_verified"
	}
	if job.State == deviceactions.JobNoRecovery {
		action = "reboot_no_recovery"
	}
	if job.State == deviceactions.JobFailed {
		action = "reboot_failed"
	}
	if job.State == deviceactions.JobAcceptedUnverified && job.Verification == "reachability_cycle_observed" {
		action = "reboot_recovered_unproven"
	}
	_ = audit.Emit(trusted.DB(), audit.Event{EntityType: "device_action", EntityID: job.MAC, Action: action, After: job, Meta: map[string]any{"actor": job.RequestedBy, "method": job.MethodID, "verification": job.Verification, "batch_id": job.BatchID}})
	if strings.TrimSpace(job.BatchID) == "" {
		_ = deviceactions.ReleaseReservations(trusted.DB(), job.ID)
	}
}

func (s *Server) handleRebootStatusV2(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", 405)
		return
	}
	j, ok := rebootJobManagerV2.Get(r.URL.Query().Get("id"))
	if !ok {
		http.Error(w, "job not found", 404)
		return
	}
	writeRebootJSON(w, 200, j)
}
func (s *Server) handleRebootHistoryV2(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", 405)
		return
	}
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	rows, err := deviceactions.ListHistory(trusted.DB(), r.URL.Query().Get("mac"), limit)
	if err != nil {
		http.Error(w, err.Error(), 500)
		return
	}
	writeRebootJSON(w, 200, rows)
}

// ---------- persistent topology-aware batch reboot ----------
func sameStringSlice(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if deviceactions.CanonicalMAC(a[i]) != deviceactions.CanonicalMAC(b[i]) {
			return false
		}
	}
	return true
}

func revalidateBatchItemConfiguration(item rebootPreflightItem) error {
	dev, err := managedByMAC(item.MAC)
	if err != nil {
		return err
	}
	if strings.TrimSpace(dev.IPv4) != strings.TrimSpace(item.IP) {
		return errors.New("configuration_changed: managed IP changed")
	}
	cap, err := deviceactions.ResolveCapabilityFromFirmwareGroup(trusted.DB(), item.MAC, deviceactions.ActionReboot)
	if err != nil {
		return err
	}
	if cap.GroupID != item.FirmwareGroupID || cap.UpdatedAt != item.CapabilityUpdatedAt {
		return errors.New("configuration_changed: firmware capability revision changed")
	}
	cred, _, err := deviceactions.ResolveEffectiveCredential(trusted.DB(), item.MAC, cap.GroupID, deviceactions.ActionReboot)
	if err != nil {
		return err
	}
	found := false
	for _, m := range orderedRebootMethods(cap) {
		if m.ID == item.MethodID && m.Type == item.MethodType {
			if ok, why := methodReady(m, cred); !ok {
				return errors.New("configuration_changed: selected method no longer ready: " + why)
			}
			found = true
			break
		}
	}
	if !found {
		return errors.New("configuration_changed: approved method no longer exists")
	}
	return nil
}
func revalidateBatchItemSnapshot(item rebootPreflightItem, allMACs []string, mode topology.DeviceOrderMode) error {
	if err := revalidateBatchItemConfiguration(item); err != nil {
		return err
	}
	plan, err := topology.PlanDeviceExecution(trusted.DB(), allMACs, mode)
	if err != nil {
		return err
	}
	for _, st := range plan.Steps {
		if deviceactions.CanonicalMAC(st.MAC) == deviceactions.CanonicalMAC(item.MAC) {
			if deviceactions.CanonicalMAC(st.ParentMAC) != deviceactions.CanonicalMAC(item.ParentMAC) || st.Depth != item.Depth || !sameStringSlice(st.Ancestors, item.Ancestors) {
				return errors.New("configuration_changed: topology execution path changed")
			}
			return nil
		}
	}
	return errors.New("configuration_changed: device no longer in execution plan")
}

func preflightPlanHash(pf rebootPreflight) string {
	raw, _ := json.Marshal(pf)
	sum := sha256.Sum256(raw)
	return fmt.Sprintf("%x", sum[:])
}

type bulkStartReq struct {
	MACs           []string              `json:"macs"`
	All            bool                  `json:"all"`
	Target         *rebootTargetSelector `json:"target,omitempty"`
	OrderMode      string                `json:"order_mode"`
	ManualOrder    []string              `json:"manual_order"`
	StartReadyOnly bool                  `json:"start_ready_only"`
}

func (s *Server) handleBulkRebootStart(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", 405)
		return
	}
	var req bulkStartReq
	if json.NewDecoder(io.LimitReader(r.Body, 128<<10)).Decode(&req) != nil {
		http.Error(w, "invalid json", 400)
		return
	}
	preq := preflightReq{MACs: req.MACs, All: req.All, Target: req.Target, OrderMode: req.OrderMode, ManualOrder: req.ManualOrder}
	mode := topology.DeviceOrderMode(req.OrderMode)
	if mode == "" {
		mode = topology.OrderDownstreamUpstream
	}
	macs, err := resolveRequestedMACs(preq)
	if err != nil {
		http.Error(w, err.Error(), 409)
		return
	}
	pf, err := buildPreflight(macs, mode)
	if err != nil {
		http.Error(w, err.Error(), 409)
		return
	}
	if pf.NotReady > 0 && !req.StartReadyOnly {
		writeRebootJSON(w, 409, map[string]any{"error": "preflight_not_ready", "preflight": pf})
		return
	}
	id := uuid.NewString()
	readyMACs := make([]string, 0, pf.Ready)
	for _, it := range pf.Items {
		if it.Ready {
			readyMACs = append(readyMACs, it.MAC)
		}
	}
	if len(readyMACs) == 0 {
		writeRebootJSON(w, 409, map[string]any{"error": "no_ready_devices", "preflight": pf})
		return
	}
	if err := deviceactions.ReservePlan(trusted.DB(), "batch", id, deviceactions.ActionReboot, readyMACs, 12*time.Hour); err != nil {
		writeRebootJSON(w, 409, map[string]any{"error": "plan_reservation_failed", "detail": err.Error(), "preflight": pf})
		return
	}
	options := map[string]any{"start_ready_only": req.StartReadyOnly}
	if req.Target != nil && !req.Target.empty() {
		options["target"] = normalizeRebootTargetSelector(*req.Target)
	}
	batch := deviceactions.ActionBatch{ID: id, Action: deviceactions.ActionReboot, Source: "manual", RequestedBy: s.actorName(r), RequestedAt: time.Now().UTC().Format(time.RFC3339), State: deviceactions.BatchPending, OrderMode: pf.OrderMode, Options: options, PlanHash: preflightPlanHash(pf)}
	items := make([]deviceactions.ActionBatchItem, 0, len(pf.Items))
	for _, it := range pf.Items {
		state := "pending"
		if !it.Ready {
			state = "not_ready"
		}
		raw, _ := json.Marshal(it)
		var m map[string]any
		_ = json.Unmarshal(raw, &m)
		items = append(items, deviceactions.ActionBatchItem{BatchID: id, Position: it.Position, MAC: it.MAC, State: state, Ready: it.Ready, Preflight: m, Detail: it.Reason})
	}
	if err := deviceactions.CreateBatch(trusted.DB(), batch, items); err != nil {
		_ = deviceactions.ReleaseReservations(trusted.DB(), id)
		http.Error(w, err.Error(), 500)
		return
	}
	_ = audit.Emit(trusted.DB(), audit.Event{EntityType: "device_action_batch", EntityID: id, Action: "created", After: batch, Meta: map[string]any{"actor": batch.RequestedBy, "plan_hash": batch.PlanHash, "ready": pf.Ready, "not_ready": pf.NotReady}})
	go s.runPersistentBulk(id, pf)
	out, _ := deviceactions.GetBatch(trusted.DB(), id)
	writeRebootJSON(w, 200, out)
}

func preferredUptime(mac string) (int64, bool) {
	cap, err := deviceactions.ResolveCapabilityFromFirmwareGroup(trusted.DB(), mac, deviceactions.ActionReboot)
	if err != nil {
		return 0, false
	}
	d, err := managedByMAC(mac)
	if err != nil {
		return 0, false
	}
	cred, _, err := deviceactions.ResolveEffectiveCredential(trusted.DB(), mac, cap.GroupID, deviceactions.ActionReboot)
	if err != nil {
		return 0, false
	}
	up, ok, _, _ := uptimeAcrossMethods(mac, d.IPv4, cap, cred)
	return up, ok
}

type rebootUptimeBaseline struct {
	seconds int64
	at      time.Time
}

func captureBaselines(items []rebootPreflightItem) map[string]rebootUptimeBaseline {
	out := map[string]rebootUptimeBaseline{}
	now := time.Now().UTC()
	for _, it := range items {
		if !it.Ready || !freshMonitoringOnline(it.MAC, it.IP) {
			continue
		}
		up, ok := loadObservation(it.MAC)
		if !ok || up.Status != "ready" || up.Seconds == nil || up.IP != it.IP {
			continue
		}
		revision, err := observationRevision(it.MAC)
		if err != nil || revision != up.Revision {
			continue
		}
		if baseline, ok := cachedUptimeBaseline(up, now); ok {
			out[it.MAC] = baseline
		}
	}
	return out
}

func cachedUptimeBaseline(o uptimeObservation, now time.Time) (rebootUptimeBaseline, bool) {
	elapsed := now.Sub(o.ObservedAt)
	if o.Seconds == nil || *o.Seconds < 0 || o.ObservedAt.IsZero() || elapsed < 0 || elapsed > 24*time.Hour {
		return rebootUptimeBaseline{}, false
	}
	return rebootUptimeBaseline{seconds: *o.Seconds + int64(elapsed.Seconds()), at: now}, true
}

func (s *Server) runPersistentBulk(id string, pf rebootPreflight) {
	b, err := deviceactions.GetBatch(trusted.DB(), id)
	if err != nil {
		return
	}
	if err := deviceactions.UpdateBatchState(trusted.DB(), id, deviceactions.BatchRunning, 0, ""); err != nil {
		return
	}
	// Use observations already recorded by normal monitoring; batch startup
	// must not make a fresh management connection to every eligible device.
	baselines := captureBaselines(pf.Items)
	targetRaw, _ := json.Marshal(b.Options["target"])
	var target rebootTargetSelector
	_ = json.Unmarshal(targetRaw, &target)
	defer deviceactions.ReleaseReservations(trusted.DB(), id)
	hardFailed := map[string]bool{}
	topologyCache := newRebootTopologyCache()
	allMACs := make([]string, 0, len(pf.Items))
	for _, x := range pf.Items {
		allMACs = append(allMACs, x.MAC)
	}
	cancelled := false
	finished := false
	defer func() {
		if !finished {
			_ = deviceactions.UpdateBatchState(trusted.DB(), id, deviceactions.BatchInterrupted, 0, "Execution stopped after a persistence error; no further reboot commands sent")
		}
	}()
	for _, item := range pf.Items {
		if want, cancelErr := deviceactions.BatchCancelIsRequested(trusted.DB(), id); cancelErr != nil {
			return
		} else if want {
			cancelled = true
			_, cancelPersistErr := trusted.DB().Exec(`UPDATE device_action_batch_items SET state='cancelled',completed_at=?,detail=CASE WHEN detail='' THEN 'Cancelled before execution' ELSE detail END WHERE batch_id=? AND state='pending'`, time.Now().UTC().Format(time.RFC3339), id)
			if cancelPersistErr != nil {
				return
			}
			break
		}
		if !item.Ready {
			continue
		}

		// REV23: a batch that began while licensed may outlive the signed offline
		// lease. Finish verification for an already-dispatched device, but never
		// send a new reboot after the license gate closes. Remaining pending items
		// become durable not_ready rows so aggregation and auto-occurrence history
		// still reach a terminal state without replaying commands after renewal.
		if ok, code, reason := s.licenseExecutionAllowed(time.Now().UTC()); !ok {
			detail := strings.TrimSpace(code + ": " + reason)
			if _, e := trusted.DB().Exec(`UPDATE device_action_batch_items SET state='not_ready',completed_at=?,detail=? WHERE batch_id=? AND state='pending' AND position>=?`, time.Now().UTC().Format(time.RFC3339), detail, id, item.Position); e != nil {
				return
			}
			break
		}

		if err := deviceactions.RenewBatchReservations(trusted.DB(), id); err != nil {
			_ = deviceactions.UpdateBatchState(trusted.DB(), id, deviceactions.BatchInterrupted, item.Position, "reservation renewal failed; stopped before dispatch")
			return
		}
		currentDev, scopeErr := managedByMAC(item.MAC)
		if scopeErr != nil || (!target.empty() && !matchDeviceToRebootTarget(currentDev, target)) {
			if e := deviceactions.UpdateBatchItem(trusted.DB(), id, item.Position, "scope_changed", "", "Device no longer matches the approved group scope"); e != nil {
				return
			}
			continue
		}
		if eligible, why := rebootOnlineEligible(item.MAC, item.IP); !eligible {
			state := "skipped_offline"
			if why != "no ICMP response" {
				state = "skipped_probe_unavailable"
			}
			if e := deviceactions.UpdateBatchItem(trusted.DB(), id, item.Position, state, "", why); e != nil {
				return
			}
			continue
		}
		if topology.DeviceOrderMode(pf.OrderMode) == topology.OrderUpstreamDownstream {
			blockedBy := ""
			for _, a := range item.Ancestors {
				if hardFailed[deviceactions.CanonicalMAC(a)] {
					blockedBy = a
					break
				}
			}
			if blockedBy != "" {
				state := "blocked_by_ancestor"
				if deviceactions.CanonicalMAC(blockedBy) == deviceactions.CanonicalMAC(item.ParentMAC) {
					state = "blocked_by_parent"
				}
				detail := "blocked because upstream dependency did not recover: " + blockedBy
				if err := deviceactions.UpdateBatchItem(trusted.DB(), id, item.Position, state, "", detail); err != nil {
					return
				}
				hardFailed[deviceactions.CanonicalMAC(item.MAC)] = true
				continue
			}
		}
		if err := revalidateBatchItemConfiguration(item); err != nil {
			if err := deviceactions.UpdateBatchItem(trusted.DB(), id, item.Position, "configuration_changed", "", err.Error()); err != nil {
				return
			}
			hardFailed[deviceactions.CanonicalMAC(item.MAC)] = true
			continue
		}
		if e := topologyCache.validate(item, allMACs, topology.DeviceOrderMode(pf.OrderMode)); e != nil {
			if e2 := deviceactions.UpdateBatchItem(trusted.DB(), id, item.Position, "configuration_changed", "", e.Error()); e2 != nil {
				return
			}
			continue
		}
		if e := deviceactions.UpdateBatchState(trusted.DB(), id, deviceactions.BatchRunning, item.Position, ""); e != nil {
			return
		}
		token := recoveryToken(item.MAC)
		if base, ok := baselines[item.MAC]; ok && strings.HasPrefix(token, "recovered:") &&
			parseSQLiteTime(strings.TrimPrefix(token, "recovered:")).After(base.at) {
			if cur, ok2 := preferredUptime(item.MAC); ok2 {
				elapsed := int64(time.Since(base.at).Seconds())
				if uptimeReset(base.seconds, cur, elapsed) {
					now := time.Now().UTC()
					pre, post := base.seconds, cur
					j := deviceactions.RebootJob{ID: deviceactions.NewExternalJobID(), MAC: item.MAC, IP: item.IP, FirmwareGroupID: item.FirmwareGroupID, FirmwareGroupName: item.FirmwareGroupName, State: deviceactions.JobAlreadyRebooted, RequestedBy: b.RequestedBy, StartedAt: now, UpdatedAt: now, Verification: "uptime_already_reset", PreUptimeSec: &pre, PostUptimeSec: &post, BatchID: id, Message: "uptime already reset during this batch; duplicate reboot skipped"}
					h := deviceactions.HistoryRow{MAC: item.MAC, Action: "reboot", RequestedBy: b.RequestedBy, Status: string(j.State), Verification: j.Verification, PreUptimeSec: &pre, PostUptimeSec: &post, Detail: j.Message, BatchID: id, CompletedAt: now.Format(time.RFC3339), DeviceName: item.Name, IPAtRequest: item.IP, FirmwareGroupID: item.FirmwareGroupID, FirmwareGroupName: item.FirmwareGroupName, CapabilityUpdatedAt: item.CapabilityUpdatedAt}
					if err := deviceactions.InsertHistory(trusted.DB(), &h); err != nil {
						return
					}
					j.HistoryID = h.ID
					if err := deviceactions.UpdateBatchItem(trusted.DB(), id, item.Position, string(j.State), j.ID, j.Message); err != nil {
						return
					}
					continue
				}
			}
		}
		req := &rebootStartV2Req{
			MAC: item.MAC, BatchID: id,
			ApprovedIP: item.IP, ApprovedMethodID: item.MethodID, ApprovedMethodType: string(item.MethodType),
		}
		j, _, e := s.startManagedReboot(item.MAC, b.RequestedBy, req)
		if e != nil {
			state := string(deviceactions.JobFailed)
			if strings.HasPrefix(e.Error(), "scope_changed:") {
				state = "scope_changed"
			} else if strings.HasPrefix(e.Error(), "configuration_changed:") {
				state = "configuration_changed"
			} else if strings.Contains(e.Error(), "batch cancelled") {
				state = "cancelled"
			}
			if err := deviceactions.UpdateBatchItem(trusted.DB(), id, item.Position, state, j.ID, e.Error()); err != nil {
				return
			}
			hardFailed[deviceactions.CanonicalMAC(item.MAC)] = true
			continue
		}
		if err := deviceactions.UpdateBatchItem(trusted.DB(), id, item.Position, "running", j.ID, ""); err != nil {
			waitRebootTerminal(j.ID)
			return
		}
		for {
			time.Sleep(2 * time.Second)
			cur, ok := rebootJobManagerV2.Get(j.ID)
			if !ok {
				if err := deviceactions.UpdateBatchItem(trusted.DB(), id, item.Position, "interrupted", j.ID, "active job state unavailable"); err != nil {
					return
				}
				hardFailed[deviceactions.CanonicalMAC(item.MAC)] = true
				break
			}
			if cur.Terminal() {
				if err := deviceactions.UpdateBatchItem(trusted.DB(), id, item.Position, string(cur.State), cur.ID, cur.Message); err != nil {
					return
				}
				hardFailure := cur.State == deviceactions.JobFailed || cur.State == deviceactions.JobNoRecovery || cur.State == deviceactions.JobInterrupted
				if cur.State == deviceactions.JobAcceptedUnverified && cur.Verification != "reachability_cycle_observed" {
					// The command may have been accepted, but the upstream device has not
					// demonstrated operational recovery. Descendants must not be rebooted
					// blindly in an upstream->downstream plan.
					hardFailure = true
				}
				if hardFailure {
					hardFailed[deviceactions.CanonicalMAC(item.MAC)] = true
				}
				break
			}
		}
	}
	state, success, errs, blocked, aggregateErr := deviceactions.AggregateBatchState(trusted.DB(), id)
	if aggregateErr != nil {
		return
	}
	if cancelled {
		state = deviceactions.BatchCancelled
	}
	if _, e := trusted.DB().Exec(`UPDATE device_action_batches SET success_count=?,error_count=?,blocked_count=? WHERE id=?`, success, errs, blocked, id); e != nil {
		return
	}
	if e := deviceactions.UpdateBatchState(trusted.DB(), id, state, len(pf.Items), fmt.Sprintf("verified=%d errors=%d skipped_or_unverified=%d", success, errs, blocked)); e != nil {
		return
	}
	finished = true
	_ = deviceactions.ReleaseReservations(trusted.DB(), id)
	_ = audit.Emit(trusted.DB(), audit.Event{EntityType: "device_action_batch", EntityID: id, Action: "finished", Meta: map[string]any{"state": state, "success": success, "errors": errs, "blocked": blocked}})
	if b.Source == "auto" {
		stamp, _ := b.Options["schedule_stamp"].(string)
		scheduleKey, _ := b.Options["schedule_key"].(string)
		scheduleID, _ := b.Options["schedule_id"].(string)
		if strings.TrimSpace(stamp) != "" && strings.TrimSpace(scheduleKey) != "" {
			_ = deviceactions.FinishAutoOccurrence(trusted.DB(), scheduleKey, stamp, state, "")
		}
		if strings.TrimSpace(scheduleID) != "" {
			updateAutoScheduleRuntime(scheduleID, func(cur *autoRebootSchedule) {
				cur.LastResult = state
				cur.LastFailureReason = ""
				cur.LastBatchID = id
			})
		}
	}
}

func (s *Server) handleBulkRebootStatus(w http.ResponseWriter, r *http.Request) {
	b, err := deviceactions.GetBatch(trusted.DB(), r.URL.Query().Get("id"))
	if errors.Is(err, sql.ErrNoRows) {
		http.Error(w, "batch not found", 404)
		return
	}
	if err != nil {
		http.Error(w, err.Error(), 500)
		return
	}
	writeRebootJSON(w, 200, b)
}

func (s *Server) handleRecentRebootBatches(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", 405)
		return
	}
	limit := 20
	if raw := strings.TrimSpace(r.URL.Query().Get("limit")); raw != "" {
		if v, err := strconv.Atoi(raw); err == nil {
			limit = v
		}
	}
	rows, err := deviceactions.ListBatches(trusted.DB(), limit)
	if err != nil {
		http.Error(w, err.Error(), 500)
		return
	}
	writeRebootJSON(w, 200, rows)
}

func (s *Server) reconcileInterruptedSinglesEvidence() {
	// Give startup DB/profile initialization a moment to settle, then use strong
	// uptime evidence to upgrade only interrupted actions that can be proven.
	time.Sleep(2 * time.Second)
	if allowed, _, _ := s.licenseExecutionAllowed(time.Now()); !allowed {
		return
	}
	rows, err := deviceactions.ListHistory(trusted.DB(), "", 200)
	if err != nil {
		return
	}
	now := time.Now().UTC()
	for _, h := range rows {
		if h.BatchID != "" || h.Status != string(deviceactions.JobInterrupted) || h.Verification != "backend_restart" || h.PreUptimeSec == nil {
			continue
		}
		requestedAt, err := time.Parse(time.RFC3339, h.RequestedAt)
		if err != nil || now.Sub(requestedAt) > 24*time.Hour {
			continue
		}
		post, ok := preferredUptime(h.MAC)
		if !ok {
			continue
		}
		elapsed := int64(now.Sub(requestedAt).Seconds())
		if !uptimeReset(*h.PreUptimeSec, post, elapsed) {
			continue
		}
		h.Status = string(deviceactions.JobVerified)
		h.Verification = "uptime_reset_after_restart"
		h.PostUptimeSec = &post
		h.CompletedAt = now.Format(time.RFC3339)
		if strings.TrimSpace(h.Detail) == "" {
			h.Detail = "reconciled after Core-X restart using device uptime reset"
		} else {
			h.Detail += "; reconciled after Core-X restart using device uptime reset"
		}
		_ = deviceactions.UpdateHistory(trusted.DB(), h)
		_ = audit.Emit(trusted.DB(), audit.Event{
			EntityType: "device_action", EntityID: h.MAC, Action: "restart_reconciled",
			After: h, Meta: map[string]any{"verification": h.Verification},
		})
	}
}

// ---------- persisted automatic reboot policies ----------
// R6 keeps the existing /api/device-actions/reboot/auto route but upgrades the
// stored value from one global schedule to a list of independently targeted
// schedules. loadAutoRebootPolicy transparently migrates the legacy R5 shape.
type autoRebootSchedule struct {
	ID                string               `json:"id"`
	Name              string               `json:"name"`
	Enabled           bool                 `json:"enabled"`
	Cadence           string               `json:"cadence"`
	Time              string               `json:"time"`
	Weekday           int                  `json:"weekday"`
	OrderMode         string               `json:"order_mode"`
	ManualOrder       []string             `json:"manual_order,omitempty"`
	Target            rebootTargetSelector `json:"target,omitempty"`
	ScopeMode         string               `json:"scope_mode"`
	Timezone          string               `json:"timezone,omitempty"`
	LastRun           string               `json:"last_run,omitempty"`
	LastAttempt       string               `json:"last_attempt,omitempty"`
	LastResult        string               `json:"last_result,omitempty"`
	LastFailureReason string               `json:"last_failure_reason,omitempty"`
	LastBatchID       string               `json:"last_batch_id,omitempty"`
}

type autoRebootPolicy struct {
	Version   int                  `json:"version"`
	Schedules []autoRebootSchedule `json:"schedules"`
}

// legacyAutoRebootConfig is the R5 wire/storage shape. It is accepted on POST
// and migrated on read so older saved settings remain usable.
type legacyAutoRebootConfig struct {
	Enabled           bool     `json:"enabled"`
	Cadence           string   `json:"cadence"`
	Time              string   `json:"time"`
	Weekday           int      `json:"weekday"`
	OrderMode         string   `json:"order_mode"`
	ManualOrder       []string `json:"manual_order,omitempty"`
	Timezone          string   `json:"timezone,omitempty"`
	LastRun           string   `json:"last_run,omitempty"`
	LastAttempt       string   `json:"last_attempt,omitempty"`
	LastResult        string   `json:"last_result,omitempty"`
	LastFailureReason string   `json:"last_failure_reason,omitempty"`
	LastBatchID       string   `json:"last_batch_id,omitempty"`
}

var autoRebootPolicyMu sync.Mutex

const autoRebootTimezone = "Africa/Cairo"

var autoRebootCairoLocation = func() *time.Location {
	loc, err := time.LoadLocation(autoRebootTimezone)
	if err != nil {
		panic("embedded Africa/Cairo timezone unavailable: " + err.Error())
	}
	return loc
}()

func autoRebootScheduleDue(c autoRebootSchedule, now time.Time) (bool, string) {
	local := now.In(autoRebootCairoLocation)
	stamp := local.Format("2006-01-02 15:04")
	if !c.Enabled || local.Format("15:04") != c.Time {
		return false, stamp
	}
	if c.Cadence == "weekly" && int(local.Weekday()) != c.Weekday {
		return false, stamp
	}
	return true, stamp
}

func defaultAutoRebootSchedule() autoRebootSchedule {
	return autoRebootSchedule{
		ID:        "legacy-default",
		Name:      "Default Auto Reboot",
		Cadence:   "weekly",
		Time:      "03:00",
		Weekday:   0,
		OrderMode: string(topology.OrderDownstreamUpstream),
		Timezone:  autoRebootTimezone,
	}
}

func normalizeAutoRebootSchedule(c autoRebootSchedule) autoRebootSchedule {
	c.ID = strings.TrimSpace(c.ID)
	c.Name = strings.TrimSpace(c.Name)
	c.Cadence = strings.ToLower(strings.TrimSpace(c.Cadence))
	c.Time = strings.TrimSpace(c.Time)
	c.OrderMode = strings.TrimSpace(c.OrderMode)
	c.Target = normalizeRebootTargetSelector(c.Target)
	if c.ScopeMode == "" {
		if c.Target.empty() {
			c.ScopeMode = "all"
		} else {
			c.ScopeMode = "groups"
		}
	}
	// R6.2 intentionally uses one explicit operational timezone for all
	// schedules. The field is retained on the wire for backward compatibility,
	// but is no longer a per-schedule control.
	c.Timezone = autoRebootTimezone
	if c.ID == "" {
		c.ID = uuid.NewString()
	}
	if c.Name == "" {
		c.Name = "Auto Reboot"
	}
	if c.Cadence == "" {
		c.Cadence = "weekly"
	}
	if c.Time == "" {
		c.Time = "03:00"
	}
	if c.OrderMode == "" {
		c.OrderMode = string(topology.OrderDownstreamUpstream)
	}
	return c
}

func legacyToAutoSchedule(c legacyAutoRebootConfig) autoRebootSchedule {
	d := defaultAutoRebootSchedule()
	d.Enabled = c.Enabled
	d.Cadence = c.Cadence
	d.Time = c.Time
	d.Weekday = c.Weekday
	d.OrderMode = c.OrderMode
	d.ManualOrder = append([]string(nil), c.ManualOrder...)
	d.Timezone = autoRebootTimezone
	d.LastRun = c.LastRun
	d.LastAttempt = c.LastAttempt
	d.LastResult = c.LastResult
	d.LastFailureReason = c.LastFailureReason
	d.LastBatchID = c.LastBatchID
	return normalizeAutoRebootSchedule(d)
}

// Legacy clients own scheduling fields, but cannot express R6 targets or runtime state.
// Project and update the same schedule, even if legacy-default is not first.
func legacyProjectionScheduleIndex(p autoRebootPolicy) int {
	for i := range p.Schedules {
		if p.Schedules[i].ID == "legacy-default" {
			return i
		}
	}
	if len(p.Schedules) > 0 {
		return 0
	}
	return -1
}

func applyLegacyAutoRebootUpdate(previous autoRebootPolicy, legacy legacyAutoRebootConfig) autoRebootPolicy {
	next := previous
	i := legacyProjectionScheduleIndex(previous)
	if i < 0 {
		next.Schedules = []autoRebootSchedule{legacyToAutoSchedule(legacy)}
		return next
	}
	next.Schedules = append([]autoRebootSchedule(nil), previous.Schedules...)
	old := next.Schedules[i]
	old.Enabled = legacy.Enabled
	old.Cadence = legacy.Cadence
	old.Time = legacy.Time
	old.Weekday = legacy.Weekday
	old.OrderMode = legacy.OrderMode
	old.ManualOrder = append([]string(nil), legacy.ManualOrder...)
	next.Schedules[i] = normalizeAutoRebootSchedule(old)
	return next
}

func loadAutoRebootPolicyUnlocked() autoRebootPolicy {
	policy := autoRebootPolicy{Version: 2, Schedules: []autoRebootSchedule{defaultAutoRebootSchedule()}}
	v, err := corexsettings.Get(trusted.DB(), "device_actions.auto_reboot")
	if err != nil || strings.TrimSpace(v) == "" {
		return policy
	}
	var raw map[string]json.RawMessage
	if json.Unmarshal([]byte(v), &raw) == nil {
		if _, ok := raw["schedules"]; ok {
			var stored autoRebootPolicy
			if json.Unmarshal([]byte(v), &stored) == nil {
				stored.Version = 2
				for i := range stored.Schedules {
					stored.Schedules[i] = normalizeAutoRebootSchedule(stored.Schedules[i])
				}
				return stored
			}
		}
	}
	var legacy legacyAutoRebootConfig
	if json.Unmarshal([]byte(v), &legacy) == nil {
		return autoRebootPolicy{Version: 2, Schedules: []autoRebootSchedule{legacyToAutoSchedule(legacy)}}
	}
	return policy
}

func loadAutoRebootPolicy() autoRebootPolicy {
	autoRebootPolicyMu.Lock()
	defer autoRebootPolicyMu.Unlock()
	return loadAutoRebootPolicyUnlocked()
}

func saveAutoRebootPolicyUnlocked(p autoRebootPolicy) error {
	p.Version = 2
	if p.Schedules == nil {
		p.Schedules = []autoRebootSchedule{}
	}
	b, _ := json.Marshal(p)
	return corexsettings.Set(trusted.DB(), "device_actions.auto_reboot", string(b))
}

func validateAutoRebootSchedule(c autoRebootSchedule) error {
	if c.ScopeMode != "all" && c.ScopeMode != "groups" {
		return errors.New("invalid scope_mode")
	}
	if c.ScopeMode == "groups" && c.Target.empty() {
		return errors.New("group scope requires at least one group")
	}
	if c.ScopeMode == "all" && !c.Target.empty() {
		return errors.New("all scope cannot contain group filters")
	}
	if c.Cadence != "daily" && c.Cadence != "weekly" {
		return errors.New("invalid cadence")
	}
	if _, err := time.Parse("15:04", c.Time); err != nil {
		return errors.New("invalid time")
	}
	if c.Weekday < 0 || c.Weekday > 6 {
		return errors.New("invalid weekday")
	}
	mode := topology.DeviceOrderMode(c.OrderMode)
	if mode != topology.OrderUpstreamDownstream && mode != topology.OrderDownstreamUpstream && mode != topology.OrderManual {
		return errors.New("invalid order_mode")
	}
	if !c.Target.empty() {
		catalog, err := groups.List(trusted.DB())
		if err != nil {
			return err
		}
		if err := validateRebootTargetSelector(c.Target, catalog); err != nil {
			return err
		}
	}
	return nil
}

func scopedMACsForAutoSchedule(c autoRebootSchedule) ([]string, error) {
	c = normalizeAutoRebootSchedule(c)
	if err := validateAutoRebootSchedule(c); err != nil {
		return nil, err
	}
	if c.Target.empty() {
		all, err := trusted.GetAll()
		if err != nil {
			return nil, err
		}
		macs := make([]string, 0, len(all))
		for _, d := range all {
			macs = append(macs, d.MAC)
		}
		return macs, nil
	}
	return resolveRebootTargetMACs(c.Target)
}

func mergeManualOrderForMACs(configured, scoped []string) []string {
	return reorderRequestedMACs(scoped, configured)
}

func autoRebootScheduleKey(id string) string {
	return "device_actions.auto_reboot:" + strings.TrimSpace(id)
}

func updateAutoScheduleRuntime(id string, fn func(*autoRebootSchedule)) {
	autoRebootPolicyMu.Lock()
	defer autoRebootPolicyMu.Unlock()
	p := loadAutoRebootPolicyUnlocked()
	for i := range p.Schedules {
		if p.Schedules[i].ID == id {
			fn(&p.Schedules[i])
			_ = saveAutoRebootPolicyUnlocked(p)
			return
		}
	}
}

func autoRebootResponse(p autoRebootPolicy) map[string]any {
	out := map[string]any{"version": 2, "schedules": p.Schedules}
	// Backward-compatible projection for an R5 UI/client. New clients use
	// schedules; old clients see the same schedule their POST updates.
	if i := legacyProjectionScheduleIndex(p); i >= 0 {
		c := p.Schedules[i]
		out["enabled"] = c.Enabled
		out["cadence"] = c.Cadence
		out["time"] = c.Time
		out["weekday"] = c.Weekday
		out["order_mode"] = c.OrderMode
		out["manual_order"] = c.ManualOrder
		out["timezone"] = c.Timezone
		out["last_run"] = c.LastRun
		out["last_attempt"] = c.LastAttempt
		out["last_result"] = c.LastResult
		out["last_failure_reason"] = c.LastFailureReason
		out["last_batch_id"] = c.LastBatchID
	}
	return out
}

func (s *Server) handleAutoRebootSettings(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodGet {
		writeRebootJSON(w, 200, autoRebootResponse(loadAutoRebootPolicy()))
		return
	}
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", 405)
		return
	}
	body, err := io.ReadAll(io.LimitReader(r.Body, 128<<10))
	if err != nil {
		http.Error(w, "invalid json", 400)
		return
	}
	var raw map[string]json.RawMessage
	if json.Unmarshal(body, &raw) != nil {
		http.Error(w, "invalid json", 400)
		return
	}

	autoRebootPolicyMu.Lock()
	defer autoRebootPolicyMu.Unlock()
	previous := loadAutoRebootPolicyUnlocked()
	previousByID := map[string]autoRebootSchedule{}
	for _, old := range previous.Schedules {
		previousByID[old.ID] = old
	}

	var next autoRebootPolicy
	if _, hasSchedules := raw["schedules"]; hasSchedules {
		if json.Unmarshal(body, &next) != nil {
			http.Error(w, "invalid json", 400)
			return
		}
		if len(next.Schedules) > 32 {
			http.Error(w, "too many schedules", 400)
			return
		}
	} else {
		// Legacy POST updates the schedule exposed by legacy GET and preserves
		// additional R6 schedules an older client does not know about.
		var legacy legacyAutoRebootConfig
		if json.Unmarshal(body, &legacy) != nil {
			http.Error(w, "invalid json", 400)
			return
		}
		next = applyLegacyAutoRebootUpdate(previous, legacy)
	}

	seenIDs := map[string]bool{}
	for i := range next.Schedules {
		c := normalizeAutoRebootSchedule(next.Schedules[i])
		if seenIDs[c.ID] {
			http.Error(w, "duplicate schedule id", 400)
			return
		}
		seenIDs[c.ID] = true
		if err := validateAutoRebootSchedule(c); err != nil {
			http.Error(w, err.Error(), 400)
			return
		}
		if c.OrderMode == string(topology.OrderManual) {
			scoped, scopeErr := scopedMACsForAutoSchedule(c)
			if scopeErr != nil {
				http.Error(w, scopeErr.Error(), 400)
				return
			}
			c.ManualOrder = mergeManualOrderForMACs(c.ManualOrder, scoped)
		}
		if old, ok := previousByID[c.ID]; ok {
			c.LastRun = old.LastRun
			c.LastAttempt = old.LastAttempt
			c.LastResult = old.LastResult
			c.LastFailureReason = old.LastFailureReason
			c.LastBatchID = old.LastBatchID
		}
		next.Schedules[i] = c
	}
	next.Version = 2
	if err := saveAutoRebootPolicyUnlocked(next); err != nil {
		http.Error(w, err.Error(), 500)
		return
	}
	writeRebootJSON(w, 200, autoRebootResponse(next))
}

func (s *Server) startAutoRebootLoop() {
	go func() {
		ticker := time.NewTicker(30 * time.Second)
		defer ticker.Stop()
		for now := range ticker.C {
			s.controlPlane.withRead(func() {
				policy := loadAutoRebootPolicy()
				for _, schedule := range policy.Schedules {
					c := normalizeAutoRebootSchedule(schedule)
					due, stamp := autoRebootScheduleDue(c, now)
					if !due {
						continue
					}
					scheduleKey := autoRebootScheduleKey(c.ID)
					if err := deviceactions.ClaimAutoOccurrence(trusted.DB(), scheduleKey, stamp); err != nil {
						if errors.Is(err, deviceactions.ErrAutoOccurrenceClaimed) {
							continue
						}
						updateAutoScheduleRuntime(c.ID, func(cur *autoRebootSchedule) {
							cur.LastAttempt = stamp
							cur.LastResult = "failed"
							cur.LastFailureReason = err.Error()
						})
						_ = audit.Emit(trusted.DB(), audit.Event{EntityType: "device_action_auto", EntityID: c.ID + ":" + stamp, Action: "occurrence_claim_failed", Meta: map[string]any{"error": err.Error(), "schedule_id": c.ID, "schedule_name": c.Name, "schedule_key": scheduleKey, "timezone": autoRebootTimezone}})
						continue
					}

					fail := func(result string, err error, action string) {
						updateAutoScheduleRuntime(c.ID, func(cur *autoRebootSchedule) {
							cur.LastAttempt = stamp
							cur.LastResult = result
							if err != nil {
								cur.LastFailureReason = err.Error()
							}
						})
						lastError := ""
						if err != nil {
							lastError = err.Error()
						}
						_ = deviceactions.FinishAutoOccurrence(trusted.DB(), scheduleKey, stamp, result, lastError)
						meta := map[string]any{"result": result, "schedule_id": c.ID, "schedule_name": c.Name, "schedule_key": scheduleKey, "timezone": autoRebootTimezone}
						if err != nil {
							meta["error"] = err.Error()
						}
						_ = audit.Emit(trusted.DB(), audit.Event{EntityType: "device_action_auto", EntityID: c.ID + ":" + stamp, Action: action, Meta: meta})
					}

					if ok, code, reason := s.licenseExecutionAllowed(now.UTC()); !ok {
						fail("blocked", fmt.Errorf("%s: %s", code, reason), "license_blocked")
						continue
					}

					macs, err := scopedMACsForAutoSchedule(c)
					if err != nil {
						fail("failed", err, "target_resolution_failed")
						continue
					}
					if len(macs) == 0 {
						fail("blocked", errors.New("automatic reboot target matched no managed devices"), "target_empty")
						continue
					}
					mode := topology.DeviceOrderMode(c.OrderMode)
					if mode == topology.OrderManual {
						macs = mergeManualOrderForMACs(c.ManualOrder, macs)
					}
					pf, err := buildPreflight(macs, mode)
					if err != nil {
						fail("failed", err, "preflight_failed")
						continue
					}

					reserveMACs := make([]string, 0, pf.Ready)
					for _, it := range pf.Items {
						if it.Ready {
							reserveMACs = append(reserveMACs, it.MAC)
						}
					}
					if len(reserveMACs) == 0 {
						fail("blocked", errors.New("no ready devices in automatic reboot plan"), "preflight_blocked")
						continue
					}
					id := uuid.NewString()
					if err := deviceactions.ReservePlan(trusted.DB(), "batch", id, deviceactions.ActionReboot, reserveMACs, 12*time.Hour); err != nil {
						fail("blocked", err, "overlap_blocked")
						continue
					}
					batch := deviceactions.ActionBatch{
						ID: id, Action: deviceactions.ActionReboot, Source: "auto", RequestedBy: "system:auto-reboot:" + c.ID,
						RequestedAt: time.Now().UTC().Format(time.RFC3339), State: deviceactions.BatchPending,
						OrderMode: pf.OrderMode, PlanHash: preflightPlanHash(pf),
						Options: map[string]any{
							"start_ready_only": true, "schedule_stamp": stamp, "schedule_key": scheduleKey,
							"schedule_id": c.ID, "schedule_name": c.Name, "timezone": autoRebootTimezone,
							"target": normalizeRebootTargetSelector(c.Target), "scope_mode": c.ScopeMode,
						},
					}
					items := make([]deviceactions.ActionBatchItem, 0, len(pf.Items))
					for _, it := range pf.Items {
						state := "pending"
						if !it.Ready {
							state = "not_ready"
						}
						raw, _ := json.Marshal(it)
						var m map[string]any
						_ = json.Unmarshal(raw, &m)
						items = append(items, deviceactions.ActionBatchItem{BatchID: id, Position: it.Position, MAC: it.MAC, State: state, Ready: it.Ready, Preflight: m, Detail: it.Reason})
					}
					if err := deviceactions.CreateAutoBatchForClaimedOccurrence(trusted.DB(), scheduleKey, stamp, batch, items); err != nil {
						_ = deviceactions.ReleaseReservations(trusted.DB(), id)
						fail("failed", err, "batch_create_failed")
						continue
					}
					updateAutoScheduleRuntime(c.ID, func(cur *autoRebootSchedule) {
						cur.LastAttempt = stamp
						cur.LastRun = stamp
						cur.LastResult = "started"
						cur.LastFailureReason = ""
						cur.LastBatchID = id
					})
					_ = audit.Emit(trusted.DB(), audit.Event{EntityType: "device_action_auto", EntityID: id, Action: "batch_started", Meta: map[string]any{"stamp": stamp, "schedule_id": c.ID, "schedule_name": c.Name, "ready": pf.Ready, "not_ready": pf.NotReady, "order_mode": pf.OrderMode, "plan_hash": batch.PlanHash}})
					go s.runPersistentBulk(id, pf)
				}
			})
		}
	}()
}

func profileLabels() map[string]string {
	return map[string]string{"openwrt-smart": "OpenWrt SSH → ubus/Web", "ddwrt-smart": "DD-WRT SSH → Web", "airos-smart": "airOS Web + optional tested SSH", "mikrotik-smart": "RouterOS REST + optional SSH", "realtek-smart": "Realtek Web"}
}
func (s *Server) handleRebootProfiles(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", 405)
		return
	}
	writeRebootJSON(w, 200, profileLabels())
}

var _ = fmt.Sprintf

func (s *Server) handleHTTPSCertKey(w http.ResponseWriter, r *http.Request) {
	mac := r.URL.Query().Get("mac")
	if _, err := managedByMAC(mac); err != nil {
		http.Error(w, "managed device not found", 404)
		return
	}
	switch r.Method {
	case http.MethodGet:
		info, err := deviceactions.HTTPSCertInfo(trusted.DB(), mac)
		if errors.Is(err, sql.ErrNoRows) {
			writeRebootJSON(w, 200, map[string]any{"mac": deviceactions.CanonicalMAC(mac), "pinned": false})
			return
		}
		if err != nil {
			http.Error(w, err.Error(), 500)
			return
		}
		writeRebootJSON(w, 200, map[string]any{"pinned": true, "key": info})
	case http.MethodDelete:
		if err := deviceactions.ResetHTTPSCert(trusted.DB(), mac); err != nil {
			http.Error(w, err.Error(), 500)
			return
		}
		_ = audit.Emit(trusted.DB(), audit.Event{EntityType: "device_action_https_cert", EntityID: deviceactions.CanonicalMAC(mac), Action: "reset", Meta: map[string]any{"actor": s.actorName(r)}})
		w.WriteHeader(204)
	default:
		http.Error(w, "method not allowed", 405)
	}
}

func (s *Server) handleBulkRebootCancel(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", 405)
		return
	}
	var req struct {
		ID string `json:"id"`
	}
	if json.NewDecoder(io.LimitReader(r.Body, 8<<10)).Decode(&req) != nil || strings.TrimSpace(req.ID) == "" {
		http.Error(w, "invalid json", 400)
		return
	}
	if err := deviceactions.RequestBatchCancel(trusted.DB(), req.ID); err != nil {
		http.Error(w, err.Error(), 409)
		return
	}
	_ = audit.Emit(trusted.DB(), audit.Event{EntityType: "device_action_batch", EntityID: req.ID, Action: "cancel_requested", Meta: map[string]any{"actor": s.actorName(r)}})
	out, err := deviceactions.GetBatch(trusted.DB(), req.ID)
	if err != nil {
		http.Error(w, err.Error(), 500)
		return
	}
	writeRebootJSON(w, 200, out)
}

// Preserve the reservation while a dispatched action is still being verified,
// even if the batch item write failed. Never dispatch another command here.
func waitRebootTerminal(id string) {
	for {
		job, ok := rebootJobManagerV2.Get(id)
		if !ok || job.Terminal() {
			return
		}
		time.Sleep(time.Second)
	}
}
