package deviceactions

import (
	"database/sql"
	"strings"
	"time"
)

type HistoryRow struct {
	ID                  string `json:"id"`
	MAC                 string `json:"mac"`
	Action              string `json:"action"`
	Profile             string `json:"profile"`
	MethodID            string `json:"method_id,omitempty"`
	MethodType          string `json:"method_type,omitempty"`
	Transport           string `json:"transport,omitempty"`
	RequestedBy         string `json:"requested_by"`
	RequestedAt         string `json:"requested_at"`
	CompletedAt         string `json:"completed_at,omitempty"`
	Status              string `json:"status"`
	Verification        string `json:"verification,omitempty"`
	PreUptimeSec        *int64 `json:"pre_uptime_sec,omitempty"`
	PostUptimeSec       *int64 `json:"post_uptime_sec,omitempty"`
	Detail              string `json:"detail,omitempty"`
	BatchID             string `json:"batch_id,omitempty"`
	DeviceName          string `json:"device_name,omitempty"`
	IPAtRequest         string `json:"ip_at_request,omitempty"`
	FirmwareGroupID     string `json:"firmware_group_id,omitempty"`
	FirmwareGroupName   string `json:"firmware_group_name,omitempty"`
	CapabilityUpdatedAt string `json:"capability_updated_at,omitempty"`
}

func InsertHistory(db *sql.DB, h *HistoryRow) error {
	if h.ID == "" {
		h.ID = randomJobID()
	}
	if h.RequestedAt == "" {
		h.RequestedAt = time.Now().UTC().Format(time.RFC3339)
	}
	_, err := db.Exec(`INSERT INTO device_action_history(id,mac,action,profile,method_id,method_type,transport,requested_by,requested_at,completed_at,status,verification,pre_uptime_sec,post_uptime_sec,detail,batch_id,device_name,ip_at_request,firmware_group_id,firmware_group_name,capability_updated_at)
        VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`, h.ID, CanonicalMAC(h.MAC), h.Action, h.Profile, h.MethodID, h.MethodType, h.Transport, h.RequestedBy, h.RequestedAt, h.CompletedAt, h.Status, h.Verification, h.PreUptimeSec, h.PostUptimeSec, h.Detail, h.BatchID, h.DeviceName, h.IPAtRequest, h.FirmwareGroupID, h.FirmwareGroupName, h.CapabilityUpdatedAt)
	return err
}

func UpdateHistory(db *sql.DB, h HistoryRow) error {
	result, err := db.Exec(`UPDATE device_action_history SET profile=?,method_id=?,method_type=?,transport=?,completed_at=?,status=?,verification=?,pre_uptime_sec=?,post_uptime_sec=?,detail=? WHERE id=?`,
		h.Profile, h.MethodID, h.MethodType, h.Transport, h.CompletedAt, h.Status, h.Verification, h.PreUptimeSec, h.PostUptimeSec, h.Detail, h.ID)
	if err != nil {
		return err
	}
	n, e := result.RowsAffected()
	if e != nil {
		return e
	}
	if n != 1 {
		return sql.ErrNoRows
	}
	return nil
}

func ListHistory(db *sql.DB, mac string, limit int) ([]HistoryRow, error) {
	if limit < 1 || limit > 200 {
		limit = 30
	}
	q := `SELECT id,mac,action,profile,COALESCE(method_id,''),COALESCE(method_type,''),COALESCE(transport,''),COALESCE(requested_by,''),requested_at,COALESCE(completed_at,''),status,COALESCE(verification,''),pre_uptime_sec,post_uptime_sec,COALESCE(detail,''),COALESCE(batch_id,''),COALESCE(device_name,''),COALESCE(ip_at_request,''),COALESCE(firmware_group_id,''),COALESCE(firmware_group_name,''),COALESCE(capability_updated_at,'') FROM device_action_history`
	args := []any{}
	if strings.TrimSpace(mac) != "" {
		q += ` WHERE lower(replace(mac,'-',':'))=?`
		args = append(args, CanonicalMAC(mac))
	}
	q += ` ORDER BY requested_at DESC LIMIT ?`
	args = append(args, limit)
	rows, err := db.Query(q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []HistoryRow{}
	for rows.Next() {
		var h HistoryRow
		var pre, post sql.NullInt64
		if err := rows.Scan(&h.ID, &h.MAC, &h.Action, &h.Profile, &h.MethodID, &h.MethodType, &h.Transport, &h.RequestedBy, &h.RequestedAt, &h.CompletedAt, &h.Status, &h.Verification, &pre, &post, &h.Detail, &h.BatchID, &h.DeviceName, &h.IPAtRequest, &h.FirmwareGroupID, &h.FirmwareGroupName, &h.CapabilityUpdatedAt); err != nil {
			return nil, err
		}
		if pre.Valid {
			v := pre.Int64
			h.PreUptimeSec = &v
		}
		if post.Valid {
			v := post.Int64
			h.PostUptimeSec = &v
		}
		out = append(out, h)
	}
	return out, rows.Err()
}
