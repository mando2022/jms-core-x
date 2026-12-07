package model

type Device struct {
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
	SourceIP     string         `json:"source_ip,omitempty"`
	Protocols    []string       `json:"protocols,omitempty"`
	LoopStatus   string         `json:"loop_status,omitempty"`
	LoopDetail   string         `json:"loop_detail,omitempty"`
	LastSeen     string         `json:"last_seen"`
	Iface        string         `json:"iface"`
	Extra        map[string]any `json:"extra"`
}

type Result struct {
	Devices []Device `json:"devices"`
}
