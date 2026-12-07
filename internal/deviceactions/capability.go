package deviceactions

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
)

const ActionReboot = "reboot"

type MethodType string

const (
	MethodSSH     MethodType = "ssh"
	MethodAdapter MethodType = "adapter"
)

type AuthMode string

const (
	AuthRequired AuthMode = "required"
	AuthOptional AuthMode = "optional"
	AuthNone     AuthMode = "none"
)

type ActionMethod struct {
	ID            string     `json:"id"`
	Type          MethodType `json:"type"`
	Enabled       bool       `json:"enabled"`
	Adapter       string     `json:"adapter,omitempty"`
	Transport     string     `json:"transport,omitempty"`
	SSHPort       int        `json:"ssh_port,omitempty"`
	Command       string     `json:"command,omitempty"`
	UptimeCommand string     `json:"uptime_command,omitempty"`
	Auth          AuthMode   `json:"auth,omitempty"`
	DisconnectOK  bool       `json:"disconnect_means_accepted,omitempty"`
	Description   string     `json:"description,omitempty"`
}

type GroupActionCapability struct {
	GroupID      string         `json:"group_id"`
	GroupName    string         `json:"group_name,omitempty"`
	Action       string         `json:"action"`
	Enabled      bool           `json:"enabled"`
	Methods      []ActionMethod `json:"methods"`
	Verification []string       `json:"verification"`
	UpdatedAt    string         `json:"updated_at,omitempty"`
}

func normalizeAction(v string) string {
	v = strings.ToLower(strings.TrimSpace(v))
	if v == "" {
		return ActionReboot
	}
	return v
}

func NormalizeCapability(c GroupActionCapability) (GroupActionCapability, error) {
	c.GroupID = strings.TrimSpace(c.GroupID)
	c.Action = normalizeAction(c.Action)
	if c.GroupID == "" {
		return c, errors.New("group_id required")
	}
	if c.Action != ActionReboot {
		return c, errors.New("unsupported action")
	}
	seen := map[string]bool{}
	out := make([]ActionMethod, 0, len(c.Methods))
	for i, m := range c.Methods {
		m.ID = strings.TrimSpace(m.ID)
		if m.ID == "" {
			m.ID = fmt.Sprintf("method-%d", i+1)
		}
		if seen[m.ID] {
			return c, fmt.Errorf("duplicate method id %q", m.ID)
		}
		seen[m.ID] = true
		m.Type = MethodType(strings.ToLower(strings.TrimSpace(string(m.Type))))
		m.Adapter = strings.ToLower(strings.TrimSpace(m.Adapter))
		m.Transport = normalizeTransport(m.Transport)
		m.Command = strings.TrimSpace(m.Command)
		m.UptimeCommand = strings.TrimSpace(m.UptimeCommand)
		m.Description = strings.TrimSpace(m.Description)
		m.Auth = AuthMode(strings.ToLower(strings.TrimSpace(string(m.Auth))))
		if m.Auth == "" {
			m.Auth = AuthRequired
		}
		switch m.Auth {
		case AuthRequired, AuthOptional, AuthNone:
		default:
			return c, fmt.Errorf("invalid auth mode for %s", m.ID)
		}
		switch m.Type {
		case MethodSSH:
			if m.SSHPort == 0 {
				m.SSHPort = 22
			}
			if m.SSHPort < 1 || m.SSHPort > 65535 {
				return c, fmt.Errorf("invalid ssh_port for %s", m.ID)
			}
			if m.Enabled && m.Command == "" {
				return c, fmt.Errorf("ssh command required for %s", m.ID)
			}
		case MethodAdapter:
			if !ValidProfile(m.Adapter) {
				return c, fmt.Errorf("invalid adapter for %s", m.ID)
			}
		default:
			return c, fmt.Errorf("invalid method type for %s", m.ID)
		}
		out = append(out, m)
	}
	c.Methods = out
	if len(c.Verification) == 0 {
		c.Verification = []string{"uptime", "monitoring"}
	}
	ver := make([]string, 0, len(c.Verification))
	seenV := map[string]bool{}
	for _, raw := range c.Verification {
		v := strings.ToLower(strings.TrimSpace(raw))
		if v != "uptime" && v != "monitoring" && v != "management" {
			return c, fmt.Errorf("invalid verification %q", raw)
		}
		if !seenV[v] {
			ver = append(ver, v)
			seenV[v] = true
		}
	}
	c.Verification = ver
	return c, nil
}

func SaveGroupCapability(db *sql.DB, c GroupActionCapability) error {
	if db == nil {
		return errors.New("trusted DB not initialized")
	}
	var err error
	c, err = NormalizeCapability(c)
	if err != nil {
		return err
	}
	var typ string
	if err := db.QueryRow(`SELECT lower(group_type) FROM groups WHERE id=?`, c.GroupID).Scan(&typ); err != nil {
		return err
	}
	if typ != "firmware" {
		return errors.New("action capability can only be attached to firmware groups")
	}
	raw, err := json.Marshal(c)
	if err != nil {
		return err
	}
	now := time.Now().UTC().Format(time.RFC3339)
	_, err = db.Exec(`INSERT INTO group_action_capabilities(group_id,action,enabled,capability_json,updated_at)
        VALUES(?,?,?,?,?) ON CONFLICT(group_id,action) DO UPDATE SET enabled=excluded.enabled,capability_json=excluded.capability_json,updated_at=excluded.updated_at`,
		c.GroupID, c.Action, boolInt(c.Enabled), string(raw), now)
	return err
}

func GetGroupCapability(db *sql.DB, groupID, action string) (GroupActionCapability, error) {
	if db == nil {
		return GroupActionCapability{}, errors.New("trusted DB not initialized")
	}
	action = normalizeAction(action)
	var raw, name, updated string
	var enabled int
	err := db.QueryRow(`SELECT c.capability_json,c.enabled,g.name,c.updated_at
        FROM group_action_capabilities c JOIN groups g ON g.id=c.group_id
        WHERE c.group_id=? AND c.action=?`, strings.TrimSpace(groupID), action).Scan(&raw, &enabled, &name, &updated)
	if err != nil {
		return GroupActionCapability{}, err
	}
	var c GroupActionCapability
	if err := json.Unmarshal([]byte(raw), &c); err != nil {
		return GroupActionCapability{}, err
	}
	c.GroupID = strings.TrimSpace(groupID)
	c.GroupName = name
	c.Action = action
	c.Enabled = enabled != 0
	c.UpdatedAt = updated
	return NormalizeCapability(c)
}

func DeleteGroupCapability(db *sql.DB, groupID, action string) error {
	if db == nil {
		return errors.New("trusted DB not initialized")
	}
	_, err := db.Exec(`DELETE FROM group_action_capabilities WHERE group_id=? AND action=?`, strings.TrimSpace(groupID), normalizeAction(action))
	return err
}

func ResolveCapabilityFromFirmwareGroup(db *sql.DB, mac, action string) (GroupActionCapability, error) {
	if db == nil {
		return GroupActionCapability{}, errors.New("trusted DB not initialized")
	}
	mac = CanonicalMAC(mac)
	rows, err := db.Query(`SELECT g.id,g.name FROM device_group_memberships m JOIN groups g ON g.id=m.group_id
        WHERE lower(replace(m.mac,'-',':'))=? AND lower(g.group_type)='firmware' ORDER BY m.created_at DESC`, mac)
	if err != nil {
		return GroupActionCapability{}, err
	}
	defer rows.Close()
	type fw struct{ id, name string }
	var all []fw
	for rows.Next() {
		var f fw
		if err := rows.Scan(&f.id, &f.name); err != nil {
			return GroupActionCapability{}, err
		}
		all = append(all, f)
	}
	if err := rows.Err(); err != nil {
		return GroupActionCapability{}, err
	}
	// Release the cursor before fetching the capability on a one-connection pool.
	if err := rows.Close(); err != nil {
		return GroupActionCapability{}, err
	}
	if len(all) == 0 {
		return GroupActionCapability{}, errors.New("managed device has no Firmware group")
	}
	if len(all) > 1 {
		return GroupActionCapability{}, errors.New("managed device has multiple Firmware groups")
	}
	c, err := GetGroupCapability(db, all[0].id, action)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return GroupActionCapability{}, errors.New("firmware group has no reboot capability")
		}
		return GroupActionCapability{}, err
	}
	c.GroupName = all[0].name
	if !c.Enabled {
		return c, errors.New("firmware group reboot capability is disabled")
	}
	enabled := 0
	for _, m := range c.Methods {
		if m.Enabled {
			enabled++
		}
	}
	if enabled == 0 {
		return c, errors.New("firmware group has no enabled reboot method")
	}
	return c, nil
}

func LegacyCapabilityFromProfile(groupID, groupName, profile string) (GroupActionCapability, error) {
	p := Profile(strings.ToLower(strings.TrimSpace(profile)))
	if !ValidProfile(string(p)) {
		return GroupActionCapability{}, errors.New("unsupported reboot profile")
	}
	return NormalizeCapability(GroupActionCapability{
		GroupID: groupID, GroupName: groupName, Action: ActionReboot, Enabled: true,
		Methods:      []ActionMethod{{ID: "legacy-adapter", Type: MethodAdapter, Enabled: true, Adapter: string(p), Transport: "https", Auth: AuthRequired}},
		Verification: []string{"uptime", "monitoring"},
	})
}

func RebootPreset(name, groupID string) (GroupActionCapability, bool) {
	key := strings.ToLower(strings.TrimSpace(name))
	var c GroupActionCapability
	c.GroupID, c.Action, c.Enabled = groupID, ActionReboot, true
	c.Verification = []string{"uptime", "monitoring", "management"}
	switch key {
	case "openwrt", "openwrt-smart":
		c.Methods = []ActionMethod{
			{ID: "ssh", Type: MethodSSH, Enabled: true, SSHPort: 22, Command: "ubus call system reboot", UptimeCommand: "ubus call system info", Auth: AuthRequired, DisconnectOK: true, Description: "OpenWrt SSH/ubus"},
			{ID: "ubus-web", Type: MethodAdapter, Enabled: true, Adapter: string(ProfileOpenWrtUBUS), Transport: "auto", Auth: AuthRequired, Description: "OpenWrt HTTP ubus fallback"},
		}
	case "ddwrt", "dd-wrt", "ddwrt-smart":
		c.Methods = []ActionMethod{
			{ID: "ssh", Type: MethodSSH, Enabled: true, SSHPort: 22, Command: "reboot", UptimeCommand: "cat /proc/uptime", Auth: AuthRequired, DisconnectOK: true, Description: "DD-WRT SSH shell"},
			{ID: "web", Type: MethodAdapter, Enabled: true, Adapter: string(ProfileDDWRTWeb), Transport: "auto", Auth: AuthRequired, Description: "DD-WRT apply.cgi fallback"},
		}
	case "airos", "ubnt", "ubiquiti", "airos-smart":
		c.Methods = []ActionMethod{
			{ID: "web", Type: MethodAdapter, Enabled: true, Adapter: string(ProfileAirOSWeb), Transport: "auto", Auth: AuthRequired, Description: "airOS web management"},
			{ID: "ssh-custom", Type: MethodSSH, Enabled: false, SSHPort: 22, Command: "", UptimeCommand: "cat /proc/uptime", Auth: AuthRequired, DisconnectOK: true, Description: "Optional firmware-tested airOS SSH command"},
		}
	case "mikrotik", "routeros", "mikrotik-smart":
		c.Methods = []ActionMethod{
			{ID: "rest", Type: MethodAdapter, Enabled: true, Adapter: string(ProfileMikroTikREST), Transport: "https", Auth: AuthRequired, Description: "RouterOS REST"},
			{ID: "ssh", Type: MethodSSH, Enabled: false, SSHPort: 22, Command: "/system reboot", UptimeCommand: ":put [/system resource get uptime]", Auth: AuthRequired, DisconnectOK: true, Description: "Optional RouterOS SSH CLI"},
		}
	case "realtek", "realtek-smart", "realtek-boa":
		c.Methods = []ActionMethod{
			{ID: "boa-web", Type: MethodAdapter, Enabled: true, Adapter: string(ProfileRealtekBoa), Transport: "http", Auth: AuthOptional, Description: "Realtek Boa web reboot (firmware form session)"},
		}
		// The captured status.htm provides a firmware-confirmed uptime row.
		// Monitoring/management recovery remains available on other variants.
		c.Verification = []string{"uptime", "monitoring", "management"}
	default:
		return GroupActionCapability{}, false
	}
	out, err := NormalizeCapability(c)
	return out, err == nil
}

func boolInt(v bool) int {
	if v {
		return 1
	}
	return 0
}
