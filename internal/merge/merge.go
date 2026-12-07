package merge

import (
	"log"
	"strings"

	"discoverypro/internal/model"
	"discoverypro/internal/sniffer"
	"discoverypro/internal/trusted"
)

// MergedDevice represents one device after combining Managed/Trusted data with
// announcement-discovery observations. Managed data remains authoritative for
// user-owned fields; protocol data enriches empty observed fields.
type MergedDevice struct {
	MAC          string         `json:"mac"`
	IPv4         string         `json:"ipv4"`
	IPv6         string         `json:"ipv6,omitempty"`
	Hostname     string         `json:"hostname"`
	Desc         string         `json:"desc"`
	Port         string         `json:"port"`
	Type         string         `json:"type"`
	Vendor       string         `json:"vendor,omitempty"`
	Model        string         `json:"model,omitempty"`
	Platform     string         `json:"platform,omitempty"`
	Version      string         `json:"version,omitempty"`
	Firmware     string         `json:"firmware,omitempty"`
	SSID         string         `json:"ssid,omitempty"`
	Capabilities string         `json:"capabilities,omitempty"`
	ChassisID    string         `json:"chassis_id,omitempty"`
	LoopStatus   string         `json:"loop_status,omitempty"`
	LoopDetail   string         `json:"loop_detail,omitempty"`
	LastSeen     string         `json:"last_seen"`
	Iface        string         `json:"iface"`
	Extra        map[string]any `json:"extra"`

	Trusted   bool     `json:"trusted"`
	Comment   string   `json:"comment,omitempty"`
	GroupName string   `json:"group,omitempty"`
	Sources   []string `json:"sources,omitempty"`
}

type MergedResult struct {
	Devices []MergedDevice `json:"devices"`
}

func GetMergedDevices() MergedResult {
	announced := sniffer.GetAnnouncementDevicesSnapshot().Devices
	trustedList, err := trusted.GetAll()
	if err != nil {
		log.Println("[merge] trusted.GetAll error:", err)
	}

	index := make(map[string]*MergedDevice)
	get := func(mac string) *MergedDevice {
		key := strings.ToLower(strings.TrimSpace(mac))
		if key == "" {
			// MAC-less announcement observations are intentionally not fused into
			// Managed inventory here. They remain visible in /api/devices/announced.
			return nil
		}
		if m, ok := index[key]; ok {
			return m
		}
		m := &MergedDevice{MAC: mac}
		index[key] = m
		return m
	}

	// Managed/Trusted remains authoritative for identity + user-owned data.
	for _, t := range trustedList {
		m := get(t.MAC)
		if m == nil {
			continue
		}
		m.MAC = t.MAC
		if t.IPv4 != "" {
			m.IPv4 = t.IPv4
		}
		if t.Name != "" {
			m.Hostname = t.Name
		}
		if t.DType != "" {
			m.Type = t.DType
		}
		if t.LastSeen != "" {
			m.LastSeen = t.LastSeen
		}
		m.Trusted = true
		m.Comment = t.Comment
		m.GroupName = t.GroupName
		m.Sources = appendSource(m.Sources, "trusted")
	}

	for _, d := range announced {
		m := get(d.MAC)
		if m == nil {
			continue
		}
		fillObserved(m, d)
		for _, p := range d.Protocols {
			m.Sources = appendSource(m.Sources, strings.ToLower(p))
		}
	}

	out := make([]MergedDevice, 0, len(index))
	for _, d := range index {
		out = append(out, *d)
	}
	return MergedResult{Devices: out}
}

func fillObserved(m *MergedDevice, d model.Device) {
	if m.MAC == "" {
		m.MAC = d.MAC
	}
	if d.IPv4 != "" && m.IPv4 == "" {
		m.IPv4 = d.IPv4
	}
	if d.IPv6 != "" && m.IPv6 == "" {
		m.IPv6 = d.IPv6
	}
	if d.Hostname != "" && m.Hostname == "" {
		m.Hostname = d.Hostname
	}
	if d.Desc != "" && m.Desc == "" {
		m.Desc = d.Desc
	}
	if d.Port != "" && m.Port == "" {
		m.Port = d.Port
	}
	if d.Type != "" && m.Type == "" {
		m.Type = d.Type
	}
	if d.Vendor != "" && m.Vendor == "" {
		m.Vendor = d.Vendor
	}
	if d.Model != "" && m.Model == "" {
		m.Model = d.Model
	}
	if d.Platform != "" && m.Platform == "" {
		m.Platform = d.Platform
	}
	if d.Version != "" && m.Version == "" {
		m.Version = d.Version
	}
	if d.Firmware != "" && m.Firmware == "" {
		m.Firmware = d.Firmware
	}
	if d.SSID != "" && m.SSID == "" {
		m.SSID = d.SSID
	}
	if d.Capabilities != "" && m.Capabilities == "" {
		m.Capabilities = d.Capabilities
	}
	if d.ChassisID != "" && m.ChassisID == "" {
		m.ChassisID = d.ChassisID
	}
	if d.LastSeen != "" && m.LastSeen == "" {
		m.LastSeen = d.LastSeen
	}
	if d.Iface != "" && m.Iface == "" {
		m.Iface = d.Iface
	}
	if d.LoopStatus != "" {
		m.LoopStatus = d.LoopStatus
		m.LoopDetail = d.LoopDetail
	}
	if len(d.Extra) > 0 {
		if m.Extra == nil {
			m.Extra = make(map[string]any)
		}
		for k, v := range d.Extra {
			if _, exists := m.Extra[k]; !exists {
				m.Extra[k] = v
			}
		}
	}
}

func appendSource(list []string, src string) []string {
	for _, s := range list {
		if s == src {
			return list
		}
	}
	return append(list, src)
}
