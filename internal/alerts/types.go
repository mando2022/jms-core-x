package alerts

import (
	"discoverypro/internal/topology"
	"time"
)

// AlertCandidate describes what would be alerted on, without actually sending any notification.
// It is designed to be deterministic and auditable.
type AlertCandidate struct {
	ID           string                 `json:"id"`
	Kind         string                 `json:"kind"` // location|device
	EntityID     string                 `json:"entity_id"`
	EntityName   string                 `json:"entity_name,omitempty"`
	Role         string                 `json:"role,omitempty"`
	GroupIDs     []string               `json:"group_ids,omitempty"`
	LocationID   string                 `json:"location_id,omitempty"`
	DataAgeSec   int                    `json:"data_age_sec,omitempty"`
	StateAgeSec  int                    `json:"state_age_sec,omitempty"`
	Count        int                    `json:"count,omitempty"`
	Severity     string                 `json:"severity"`      // critical|major|minor|warning|info
	SeverityRank int                    `json:"severity_rank"` // for stable sorting
	State        string                 `json:"state"`         // effective state (ONLINE/OFFLINE/...)
	Cause        string                 `json:"cause,omitempty"`
	Impact       string                 `json:"impact,omitempty"` // LOCAL|UPSTREAM|NONE
	CauseDevice  string                 `json:"cause_device_id,omitempty"`
	Title        string                 `json:"title"`
	Message      string                 `json:"message"`
	CreatedAt    time.Time              `json:"created_at"`
	Branch       *topology.BranchOutage `json:"-"`

	// Optional readiness explainability (only used by Alert Readiness UI).
	SuppressedBucket string `json:"suppressed_bucket,omitempty"` // waiting|policy
	SuppressedReason string `json:"suppressed_reason,omitempty"`
}

type Summary struct {
	Total    int `json:"total"`
	Critical int `json:"critical"`
	Major    int `json:"major"`
	Minor    int `json:"minor"`
	Warning  int `json:"warning"`
	Info     int `json:"info"`
}

func EmptySummary() Summary {
	return Summary{}
}
