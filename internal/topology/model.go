package topology

// TopologyLink represents an UPLINK dependency between two location groups.
//
// The model is intentionally medium-agnostic (wired/wireless/mixed). The medium
// is presentation metadata and should not affect dependency reasoning.
type TopologyLink struct {
	ID                  string  `json:"id"`
	FromLocationID      string  `json:"from_location_id"`
	ToLocationID        string  `json:"to_location_id"`
	UpstreamDeviceMAC   *string `json:"upstream_device_mac,omitempty"`
	DownstreamDeviceMAC *string `json:"downstream_device_mac,omitempty"`
	Priority            int     `json:"priority"`
	Enabled             bool    `json:"enabled"`
	CreatedAt           string  `json:"created_at"`
	UpdatedAt           string  `json:"updated_at"`
}

// LocationNode is a tree node for location groups.
type LocationNode struct {
	ID       string         `json:"id"`
	Name     string         `json:"name"`
	Color    string         `json:"color"`
	Depth    int            `json:"depth"`
	Children []LocationNode `json:"children"`

	// --- Phase B: computed health (additive; safe for older clients) ---
	// Status/Cause are kept for backwards compatibility and represent the effective outcome.
	Status string `json:"status,omitempty"` // ONLINE|OFFLINE|UNREACHABLE_UPSTREAM|UNKNOWN
	Cause  string `json:"cause,omitempty"`  // LOCAL_DOWN|ANCESTOR_DOWN|UPSTREAM_DEVICE_DOWN|NONE|UNKNOWN

	// --- Sprint: Explainable health (additive) ---
	LocalStatus     string `json:"local_status,omitempty"`     // status derived from local devices only
	UplinkStatus    string `json:"uplink_status,omitempty"`    // status derived from upstream dependency
	EffectiveStatus string `json:"effective_status,omitempty"` // final status after propagation (mirrors Status)
	CauseDeviceID   string `json:"cause_device_id,omitempty"`  // optional device_id (MAC) responsible for failure

	Counts *LocationCounts `json:"counts,omitempty"`

	// --- Sprint: impact/blast radius (additive) ---
	ImpactDevices   int `json:"impact_devices,omitempty"`
	ImpactLocations int `json:"impact_locations,omitempty"`

	// --- Sprint: confidence (additive) ---
	Confidence int `json:"confidence,omitempty"`
}

type LocationCounts struct {
	Total   int `json:"total"`
	Online  int `json:"online"`
	Offline int `json:"offline"`
}
