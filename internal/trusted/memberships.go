package trusted

import (
	"database/sql"
	"errors"
	"time"
)

type DeviceGroupMembership struct {
	MAC       string `json:"mac"`
	GroupID   string `json:"group_id"`
	Kind      string `json:"kind"`
	CreatedAt string `json:"created_at"`
}

func ensureTrustedDB() error {
	if db == nil {
		return errors.New("trusted DB not initialized")
	}
	return nil
}

// AddMembership يضيف عضوية جهاز داخل جروب (many-to-many)
func AddMembership(mac, groupID, kind string) error {
	DbMu.Lock()
	defer DbMu.Unlock()

	if err := ensureTrustedDB(); err != nil {
		return err
	}

	if !IsValidMAC(mac) {
		return errors.New("invalid mac")
	}
	if groupID == "" {
		return errors.New("group_id is required")
	}
	if kind == "" {
		return errors.New("kind is required")
	}

	_, err := db.Exec(`
		INSERT OR IGNORE INTO device_group_memberships(mac, group_id, kind, created_at)
		VALUES(?, ?, ?, ?)
	`, mac, groupID, kind, time.Now().Format(time.RFC3339))
	return err
}

// RemoveMembership يحذف عضوية جهاز من جروب
func RemoveMembership(mac, groupID string) error {
	DbMu.Lock()
	defer DbMu.Unlock()

	if err := ensureTrustedDB(); err != nil {
		return err
	}
	if !IsValidMAC(mac) {
		return errors.New("invalid mac")
	}
	if groupID == "" {
		return errors.New("group_id is required")
	}

	_, err := db.Exec(`
		DELETE FROM device_group_memberships
		WHERE mac = ? AND group_id = ?
	`, mac, groupID)
	return err
}

// ListMembershipsByMAC يرجع كل عضويات الجهاز
func ListMembershipsByMAC(mac string) ([]DeviceGroupMembership, error) {
	DbMu.Lock()
	defer DbMu.Unlock()

	if err := ensureTrustedDB(); err != nil {
		return nil, err
	}
	if !IsValidMAC(mac) {
		return nil, errors.New("invalid mac")
	}

	rows, err := db.Query(`
		SELECT mac, group_id, kind, created_at
		FROM device_group_memberships
		WHERE mac = ?
		ORDER BY kind, created_at
	`, mac)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []DeviceGroupMembership
	for rows.Next() {
		var m DeviceGroupMembership
		if err := rows.Scan(&m.MAC, &m.GroupID, &m.Kind, &m.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

// ListMembershipsByGroup يرجع كل الأجهزة اللي داخل جروب معيّن
func ListMembershipsByGroup(groupID string) ([]DeviceGroupMembership, error) {
	DbMu.Lock()
	defer DbMu.Unlock()

	if err := ensureTrustedDB(); err != nil {
		return nil, err
	}
	if groupID == "" {
		return nil, errors.New("group_id is required")
	}

	rows, err := db.Query(`
		SELECT mac, group_id, kind, created_at
		FROM device_group_memberships
		WHERE group_id = ?
		ORDER BY kind, created_at
	`, groupID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []DeviceGroupMembership
	for rows.Next() {
		var m DeviceGroupMembership
		if err := rows.Scan(&m.MAC, &m.GroupID, &m.Kind, &m.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

// ReplaceMembershipsForKind يستبدل عضويات الجهاز لنوع Kind محدد (مثلاً software)
// مهم لمرحلة inference لاحقًا
func ReplaceMembershipsForKind(mac, kind string, groupIDs []string) error {
	DbMu.Lock()
	defer DbMu.Unlock()

	if err := ensureTrustedDB(); err != nil {
		return err
	}
	if !IsValidMAC(mac) {
		return errors.New("invalid mac")
	}
	if kind == "" {
		return errors.New("kind is required")
	}

	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer func() {
		_ = tx.Rollback()
	}()

	// حذف القديم لنفس kind
	if _, err := tx.Exec(`
		DELETE FROM device_group_memberships
		WHERE mac = ? AND kind = ?
	`, mac, kind); err != nil {
		return err
	}

	// إدراج الجديد
	now := time.Now().Format(time.RFC3339)
	for _, gid := range groupIDs {
		if gid == "" {
			continue
		}
		if _, err := tx.Exec(`
			INSERT OR IGNORE INTO device_group_memberships(mac, group_id, kind, created_at)
			VALUES(?, ?, ?, ?)
		`, mac, gid, kind, now); err != nil {
			return err
		}
	}

	if err := tx.Commit(); err != nil {
		return err
	}
	return nil
}

// For internal use in other packages (optional)
func queryRowExists(q string, args ...any) (bool, error) {
	if err := ensureTrustedDB(); err != nil {
		return false, err
	}
	row := db.QueryRow(q, args...)
	var v int
	err := row.Scan(&v)
	if err == sql.ErrNoRows {
		return false, nil
	}
	return err == nil, err
}
