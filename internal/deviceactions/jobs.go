package deviceactions

import (
	"crypto/rand"
	"encoding/hex"
	"strings"
	"sync"
	"time"
)

type JobState string

const (
	JobSending            JobState = "sending"
	JobWaitingDown        JobState = "waiting_down"
	JobWaitingUp          JobState = "waiting_up"
	JobVerified           JobState = "verified"
	JobAlreadyRebooted    JobState = "already_rebooted"
	JobAcceptedUnverified JobState = "accepted_unverified"
	JobNoRecovery         JobState = "no_recovery"
	JobFailed             JobState = "failed"
	JobInterrupted        JobState = "interrupted"
)

type RebootJob struct {
	ID                string     `json:"id"`
	MAC               string     `json:"mac"`
	IP                string     `json:"ip"`
	Family            Family     `json:"family"`
	Profile           Profile    `json:"profile"`
	FirmwareGroupID   string     `json:"firmware_group_id,omitempty"`
	FirmwareGroupName string     `json:"firmware_group_name,omitempty"`
	Adapter           string     `json:"adapter,omitempty"`
	MethodID          string     `json:"method_id,omitempty"`
	MethodType        MethodType `json:"method_type,omitempty"`
	Scheme            string     `json:"scheme,omitempty"`
	State             JobState   `json:"state"`
	Message           string     `json:"message,omitempty"`
	RequestedBy       string     `json:"requested_by,omitempty"`
	StartedAt         time.Time  `json:"started_at"`
	UpdatedAt         time.Time  `json:"updated_at"`
	DownAt            *time.Time `json:"down_at,omitempty"`
	UpAt              *time.Time `json:"up_at,omitempty"`
	Verification      string     `json:"verification,omitempty"`
	PreUptimeAt       time.Time  `json:"pre_uptime_at,omitempty"`
	PreUptimeSec      *int64     `json:"pre_uptime_sec,omitempty"`
	PostUptimeSec     *int64     `json:"post_uptime_sec,omitempty"`
	HistoryID         string     `json:"history_id,omitempty"`
	BatchID           string     `json:"batch_id,omitempty"`
}

func (j RebootJob) Terminal() bool {
	switch j.State {
	case JobVerified, JobAlreadyRebooted, JobAcceptedUnverified, JobNoRecovery, JobFailed, JobInterrupted:
		return true
	default:
		return false
	}
}

type JobManager struct {
	mu   sync.Mutex
	jobs map[string]RebootJob
}

func NewJobManager() *JobManager { return &JobManager{jobs: map[string]RebootJob{}} }

func normalizeJobMAC(v string) string {
	v = strings.ToLower(strings.TrimSpace(v))
	v = strings.ReplaceAll(v, "-", ":")
	return v
}

func randomJobID() string {
	b := make([]byte, 12)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

// NewExternalJobID creates an identifier for terminal bulk records that do not
// enter the active in-memory job manager.
func NewExternalJobID() string { return randomJobID() }

func (m *JobManager) pruneLocked(now time.Time) {
	for id, j := range m.jobs {
		if j.Terminal() && now.Sub(j.UpdatedAt) > 24*time.Hour {
			delete(m.jobs, id)
		}
	}
}

func (m *JobManager) ActiveForMAC(mac string) (RebootJob, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.pruneLocked(time.Now().UTC())
	key := normalizeJobMAC(mac)
	for _, j := range m.jobs {
		if normalizeJobMAC(j.MAC) == key && !j.Terminal() {
			return j, true
		}
	}
	return RebootJob{}, false
}

func (m *JobManager) Create(mac, ip string, family Family, profile Profile, requestedBy string) (RebootJob, bool) {
	return m.CreateWithID("", mac, ip, family, profile, requestedBy)
}

// CreateWithID lets the durable reservation layer allocate the same identifier
// before the in-memory job is created. This closes the gap where a batch and a
// manual action could both pass preflight for the same device.
func (m *JobManager) CreateWithID(id, mac, ip string, family Family, profile Profile, requestedBy string) (RebootJob, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.pruneLocked(time.Now().UTC())
	macKey := normalizeJobMAC(mac)
	for _, j := range m.jobs {
		if normalizeJobMAC(j.MAC) == macKey && !j.Terminal() {
			return j, false
		}
	}
	if strings.TrimSpace(id) == "" {
		id = randomJobID()
	}
	now := time.Now().UTC()
	j := RebootJob{
		ID: strings.TrimSpace(id), MAC: strings.TrimSpace(mac), IP: strings.TrimSpace(ip),
		Family: family, Profile: profile, State: JobSending, RequestedBy: strings.TrimSpace(requestedBy),
		StartedAt: now, UpdatedAt: now,
	}
	m.jobs[j.ID] = j
	return j, true
}

func (m *JobManager) Get(id string) (RebootJob, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	j, ok := m.jobs[strings.TrimSpace(id)]
	return j, ok
}

func (m *JobManager) Update(id string, fn func(*RebootJob)) (RebootJob, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	j, ok := m.jobs[strings.TrimSpace(id)]
	if !ok {
		return RebootJob{}, false
	}
	fn(&j)
	j.UpdatedAt = time.Now().UTC()
	m.jobs[j.ID] = j
	return j, true
}
