package pingx

import "time"

type SchedulerDebugInfo struct {
	DeviceID       string      `json:"deviceId"`
	Role           DeviceRole  `json:"role"`
	GroupID        string      `json:"groupId"`
	ParentID       *string     `json:"parentId,omitempty"`
	Priority       *int        `json:"priority,omitempty"`
	Health         HealthState `json:"health"`
	NextIntervalMs int64       `json:"nextIntervalMs"`
	Reasons        []string    `json:"reasons"`
	NextRunAt      time.Time   `json:"nextRunAt"`
}
