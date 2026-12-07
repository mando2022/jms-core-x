package groups

import (
	"database/sql"
	"errors"
	"fmt"
	"github.com/google/uuid"
	"strings"

	"discoverypro/internal/trusted"
)

// توليد ID نصي ثابت
func NewID() string {
	return "grp_" + uuid.New().String()
}

var ErrGroupInUse = errors.New("role or location group is still assigned to managed devices")

// -------------------------
// إضافة جروب جديد
// -------------------------
func Add(db *sql.DB, g *Group) error {

	trusted.DbMu.Lock()
	defer trusted.DbMu.Unlock()

	if g.ID == "" {
		g.ID = NewID()
	}

	if g.Color == "" {
		g.Color = "#1e90ff"
	}
	if g.Priority == "" {
		g.Priority = "NORMAL"
	}
	if g.GroupType == "" {
		g.GroupType = "tag"
	}

	_, err := db.Exec(`
    INSERT INTO groups (id, name, color, description, priority, group_type, role_id, policy_id)
    VALUES (?, ?, ?, ?, ?, ?, ?, ?)
`, g.ID, g.Name, g.Color, g.Description, g.Priority, g.GroupType, g.RoleID, g.PolicyID)

	if err != nil {
		return fmt.Errorf("insert group: %w", err)
	}

	return nil
}

// -------------------------
// // ⚠️ IMPORTANT:
// Any SQL string below MUST contain SQL only.
// Do NOT place Go code (if / for / etc) inside backticks.
// This function previously broke the whole UI due to invalid SQL.
// -------------------------
func List(db *sql.DB) ([]Group, error) {
	trusted.DbMu.Lock()
	defer trusted.DbMu.Unlock()

	// نحاول نقرأ priority (لو العمود موجود)
	rows, err := db.Query(`
    SELECT id, name, COALESCE(color,''), COALESCE(description,''), COALESCE(priority,''), COALESCE(group_type,''), role_id, policy_id
    FROM groups
    ORDER BY name ASC;
`)
	priorityExists := true
	if err != nil {
		// fallback لو جدول قديم مفيهوش العمود
		priorityExists = false
		rows, err = db.Query(`
			SELECT id, name, COALESCE(color,''), COALESCE(description,'')
			FROM groups
			ORDER BY name ASC;
		`)
		if err != nil {
			return nil, fmt.Errorf("select groups: %w", err)
		}
	}
	defer rows.Close()

	out := []Group{}
	for rows.Next() {
		var g Group
		if priorityExists {
			var roleID sql.NullString
			var policyID sql.NullString
			if err := rows.Scan(
				&g.ID, &g.Name, &g.Color, &g.Description, &g.Priority, &g.GroupType, &roleID, &policyID,
			); err != nil {
				return nil, fmt.Errorf("scan group: %w", err)
			}

			if roleID.Valid {
				v := roleID.String
				g.RoleID = &v
			}
			if policyID.Valid {
				v := policyID.String
				g.PolicyID = &v
			}

			if g.Priority == "" {
				g.Priority = "NORMAL"
			}
			if g.GroupType == "" {
				g.GroupType = "tag"
			}

		} else {
			if err := rows.Scan(&g.ID, &g.Name, &g.Color, &g.Description); err != nil {
				return nil, fmt.Errorf("scan group: %w", err)
			}
			g.Priority = "NORMAL"
		}
		out = append(out, g)
	}

	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("rows group: %w", err)
	}

	return out, nil
}

// GetByID returns a group by id (best-effort helper for audit/change history).
func GetByID(db *sql.DB, id string) (*Group, error) {
	id = strings.TrimSpace(id)
	if id == "" {
		return nil, fmt.Errorf("missing_id")
	}

	trusted.DbMu.Lock()
	defer trusted.DbMu.Unlock()

	row := db.QueryRow(`SELECT id, name, color, description, priority, group_type, role_id, policy_id FROM groups WHERE id = ?`, id)
	var g Group
	var roleID sql.NullString
	var policyID sql.NullString
	if err := row.Scan(&g.ID, &g.Name, &g.Color, &g.Description, &g.Priority, &g.GroupType, &roleID, &policyID); err != nil {
		return nil, err
	}
	if roleID.Valid {
		v := roleID.String
		g.RoleID = &v
	}
	if policyID.Valid {
		v := policyID.String
		g.PolicyID = &v
	}
	if g.Priority == "" {
		g.Priority = "NORMAL"
	}
	if g.GroupType == "" {
		g.GroupType = "tag"
	}
	return &g, nil
}

// -------------------------
// تحديث جروب
// -------------------------
func Update(db *sql.DB, g *Group) error {

	trusted.DbMu.Lock()
	defer trusted.DbMu.Unlock()
	if g.Priority == "" {
		g.Priority = "NORMAL"
	}
	if g.GroupType == "" {
		g.GroupType = "tag"
	}
	tx, err := db.Begin()
	if err != nil {
		return fmt.Errorf("begin group update: %w", err)
	}
	defer tx.Rollback()

	var oldType string
	if err := tx.QueryRow(`SELECT group_type FROM groups WHERE id=?`, g.ID).Scan(&oldType); err != nil {
		return fmt.Errorf("read existing group: %w", err)
	}
	oldType = strings.ToLower(strings.TrimSpace(oldType))
	newType := strings.ToLower(strings.TrimSpace(g.GroupType))
	if oldType != newType {
		var membershipCount int
		if err := tx.QueryRow(`SELECT COUNT(*) FROM device_group_memberships WHERE group_id=?`, g.ID).Scan(&membershipCount); err != nil {
			return fmt.Errorf("count group memberships: %w", err)
		}
		if membershipCount > 0 {
			return fmt.Errorf("group_type_change_requires_membership_migration")
		}
	}

	if _, err = tx.Exec(`
    UPDATE groups
    SET name = ?, color = ?, description = ?, priority = ?, group_type = ?, role_id = ?, policy_id = ?
    WHERE id = ?;
`, g.Name, g.Color, g.Description, g.Priority, g.GroupType, g.RoleID, g.PolicyID, g.ID); err != nil {
		return fmt.Errorf("update group: %w", err)
	}
	if oldType == "location" && newType != "location" {
		if _, err = tx.Exec(`DELETE FROM topology_location_geo WHERE location_id = ?`, g.ID); err != nil {
			return fmt.Errorf("cleanup location geo: %w", err)
		}
	}
	if strings.ToLower(strings.TrimSpace(g.GroupType)) != "firmware" {
		if _, err = tx.Exec(`DELETE FROM group_action_credentials WHERE group_id = ?`, g.ID); err != nil {
			return fmt.Errorf("cleanup group credentials: %w", err)
		}
		if _, err = tx.Exec(`DELETE FROM group_action_capabilities WHERE group_id = ?`, g.ID); err != nil {
			return fmt.Errorf("cleanup group capabilities: %w", err)
		}
	}
	if err = tx.Commit(); err != nil {
		return fmt.Errorf("commit group update: %w", err)
	}
	return nil
}

// -------------------------
// حذف جروب
// -------------------------
func Delete(db *sql.DB, id string) error {

	trusted.DbMu.Lock()
	defer trusted.DbMu.Unlock()
	tx, err := db.Begin()
	if err != nil {
		return fmt.Errorf("begin group delete: %w", err)
	}
	defer tx.Rollback()
	var kind string
	err = tx.QueryRow(`SELECT lower(trim(group_type)) FROM groups WHERE id=?`, id).Scan(&kind)
	if err != nil && err != sql.ErrNoRows {
		return fmt.Errorf("read group to delete: %w", err)
	}
	if kind == "location" || kind == "role" {
		var inUse bool
		if err := tx.QueryRow(`SELECT EXISTS(SELECT 1 FROM device_group_memberships WHERE group_id=?)`, id).Scan(&inUse); err != nil {
			return err
		}
		if inUse {
			return ErrGroupInUse
		}
	}
	if kind == "location" {
		var linked bool
		if err := tx.QueryRow(`SELECT EXISTS(SELECT 1 FROM topology_links WHERE from_location_id=? OR to_location_id=?)`, id, id).Scan(&linked); err != nil {
			return err
		}
		if linked {
			return ErrGroupInUse
		}
	}
	if _, err = tx.Exec(`DELETE FROM notification_settings WHERE scope_type=? AND scope_group_id=? AND scope_type IN ('role','location')`, kind, id); err != nil {
		return fmt.Errorf("delete scoped notification rules: %w", err)
	}
	if _, err = tx.Exec(`DELETE FROM device_group_memberships WHERE group_id = ?`, id); err != nil {
		return fmt.Errorf("delete group memberships: %w", err)
	}
	if _, err = tx.Exec(`DELETE FROM group_action_credentials WHERE group_id = ?`, id); err != nil {
		return fmt.Errorf("delete group credentials: %w", err)
	}
	if _, err = tx.Exec(`DELETE FROM group_action_capabilities WHERE group_id = ?`, id); err != nil {
		return fmt.Errorf("delete group capabilities: %w", err)
	}
	if _, err = tx.Exec(`DELETE FROM topology_location_geo WHERE location_id = ?`, id); err != nil {
		return fmt.Errorf("delete group geo metadata: %w", err)
	}
	if _, err = tx.Exec(`DELETE FROM groups WHERE id = ?`, id); err != nil {
		return fmt.Errorf("delete group: %w", err)
	}
	if err = tx.Commit(); err != nil {
		return fmt.Errorf("commit group delete: %w", err)
	}
	return nil
}
