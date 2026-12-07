package incidents

// Minimal incident engine (Phase 2).
// NOTE: Users/RBAC/ownership are intentionally deferred.

type IncidentStatus string

const (
	StatusOpen     IncidentStatus = "open"
	StatusAck      IncidentStatus = "ack"
	StatusResolved IncidentStatus = "resolved"
)

type Incident struct {
	ID           string         `json:"id"`
	RootCauseKey string         `json:"root_cause_key"`
	Title        string         `json:"title"`
	Severity     string         `json:"severity"`
	Status       IncidentStatus `json:"status"`
	CreatedAt    string         `json:"created_at"`
	UpdatedAt    string         `json:"updated_at"`
	ResolvedAt   *string        `json:"resolved_at,omitempty"`
}

type IncidentEvent struct {
	ID         string `json:"id"`
	IncidentID string `json:"incident_id"`
	Type       string `json:"type"`
	Message    string `json:"message"`
	At         string `json:"at"`
}

type IncidentEntity struct {
	IncidentID string `json:"incident_id"`
	EntityType string `json:"entity_type"` // "location" | "device"
	EntityID   string `json:"entity_id"`   // location_id or device mac
	Role       string `json:"role"`        // e.g. "root" | "affected"
}
