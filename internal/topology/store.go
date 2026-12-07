package topology

import (
	"database/sql"
	"errors"
	"strings"
	"time"

	"github.com/google/uuid"
)

var (
	ErrInvalidLink            = errors.New("invalid_link")
	ErrLinkNotFound           = errors.New("link_not_found")
	ErrLocationsMustDiffer    = errors.New("locations_must_differ")
	ErrCycleNotAllowed        = errors.New("cycle_not_allowed")
	ErrDeviceUpstreamConflict = errors.New("device_upstream_conflict")
	ErrMaxDepthExceeded       = errors.New("max_depth_exceeded")
	ErrLocationNotFound       = errors.New("location_not_found")
)

type linkQueryer interface {
	Query(query string, args ...any) (*sql.Rows, error)
	QueryRow(query string, args ...any) *sql.Row
}

// ListLinks returns all topology links.
func ListLinks(db *sql.DB) ([]TopologyLink, error) { return listLinks(db) }

func listLinks(q linkQueryer) ([]TopologyLink, error) {
	rows, err := q.Query(`
		SELECT id, from_location_id, to_location_id, upstream_device_mac, downstream_device_mac,
		       priority, enabled, created_at, updated_at
		FROM topology_links
		ORDER BY from_location_id, priority, to_location_id
	`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []TopologyLink
	for rows.Next() {
		var l TopologyLink
		var up sql.NullString
		var down sql.NullString
		var enabledInt int
		if err := rows.Scan(&l.ID, &l.FromLocationID, &l.ToLocationID, &up, &down, &l.Priority, &enabledInt, &l.CreatedAt, &l.UpdatedAt); err != nil {
			return nil, err
		}
		if up.Valid {
			v := strings.TrimSpace(up.String)
			l.UpstreamDeviceMAC = &v
		}
		if down.Valid {
			v := strings.TrimSpace(down.String)
			l.DownstreamDeviceMAC = &v
		}
		l.Enabled = enabledInt != 0
		out = append(out, l)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

func normalizeLink(l TopologyLink, locationIDs map[string]bool) (TopologyLink, error) {
	l.FromLocationID = strings.TrimSpace(l.FromLocationID)
	l.ToLocationID = strings.TrimSpace(l.ToLocationID)
	if l.FromLocationID == "" || l.ToLocationID == "" {
		return TopologyLink{}, ErrInvalidLink
	}
	if l.FromLocationID == l.ToLocationID {
		return TopologyLink{}, ErrLocationsMustDiffer
	}
	if locationIDs != nil && (!locationIDs[l.FromLocationID] || !locationIDs[l.ToLocationID]) {
		return TopologyLink{}, ErrLocationNotFound
	}
	if l.Priority <= 0 {
		l.Priority = 1
	}
	if l.UpstreamDeviceMAC != nil {
		v := strings.ToLower(strings.TrimSpace(*l.UpstreamDeviceMAC))
		if v == "" {
			l.UpstreamDeviceMAC = nil
		} else {
			l.UpstreamDeviceMAC = &v
		}
	}
	if l.DownstreamDeviceMAC != nil {
		v := strings.ToLower(strings.TrimSpace(*l.DownstreamDeviceMAC))
		if v == "" {
			l.DownstreamDeviceMAC = nil
		} else {
			l.DownstreamDeviceMAC = &v
		}
	}
	return l, nil
}

// CreateLink performs replacement + validation + insert in one SQL transaction.
// No existing link is disabled unless the complete candidate graph validates and
// the final insert can commit.
func CreateLink(db *sql.DB, l TopologyLink, locationIDs map[string]bool) (TopologyLink, error) {
	tx, err := db.Begin()
	if err != nil {
		return TopologyLink{}, err
	}
	defer tx.Rollback()
	created, err := CreateLinkTx(tx, l, locationIDs)
	if err != nil {
		return TopologyLink{}, err
	}
	if err := tx.Commit(); err != nil {
		return TopologyLink{}, err
	}
	return created, nil
}

// CreateLinkTx is the transaction-aware form used when topology is one part of
// a larger atomic operation (for example Managed-device onboarding topology).
// The caller owns commit/rollback.
func CreateLinkTx(tx *sql.Tx, l TopologyLink, locationIDs map[string]bool) (TopologyLink, error) {
	var err error
	l, err = normalizeLink(l, locationIDs)
	if err != nil {
		return TopologyLink{}, err
	}
	if strings.TrimSpace(l.ID) == "" {
		l.ID = uuid.NewString()
	}
	now := time.Now().UTC().Format(time.RFC3339)
	l.CreatedAt, l.UpdatedAt = now, now

	existing, err := listLinks(tx)
	if err != nil {
		return TopologyLink{}, err
	}
	_, disableIDs, err := PlanCreateLink(existing, l, 4)
	if err != nil {
		return TopologyLink{}, err
	}
	for _, id := range disableIDs {
		if _, err := tx.Exec(`UPDATE topology_links SET enabled=0, updated_at=? WHERE id=?`, now, id); err != nil {
			return TopologyLink{}, err
		}
	}
	en := 1
	if !l.Enabled {
		en = 0
	}
	if _, err := tx.Exec(`
		INSERT INTO topology_links(id, from_location_id, to_location_id, upstream_device_mac, downstream_device_mac, priority, enabled, created_at, updated_at)
		VALUES(?, ?, ?, ?, ?, ?, ?, ?, ?)
	`, l.ID, l.FromLocationID, l.ToLocationID, l.UpstreamDeviceMAC, l.DownstreamDeviceMAC, l.Priority, en, l.CreatedAt, l.UpdatedAt); err != nil {
		return TopologyLink{}, err
	}
	return l, nil
}

// UpdateLink is atomic for exactly the same reason as CreateLink: replacement
// effects are planned and validated in memory before any SQL mutation occurs.
func UpdateLink(db *sql.DB, l TopologyLink, locationIDs map[string]bool) (TopologyLink, error) {
	l.ID = strings.TrimSpace(l.ID)
	if l.ID == "" {
		return TopologyLink{}, ErrInvalidLink
	}
	var err error
	l, err = normalizeLink(l, locationIDs)
	if err != nil {
		return TopologyLink{}, err
	}
	now := time.Now().UTC().Format(time.RFC3339)
	l.UpdatedAt = now

	tx, err := db.Begin()
	if err != nil {
		return TopologyLink{}, err
	}
	defer tx.Rollback()
	existing, err := listLinks(tx)
	if err != nil {
		return TopologyLink{}, err
	}
	for i := range existing {
		if existing[i].ID == l.ID {
			l.CreatedAt = existing[i].CreatedAt
			break
		}
	}
	_, disableIDs, err := PlanUpdateLink(existing, l, 4)
	if err != nil {
		return TopologyLink{}, err
	}

	for _, id := range disableIDs {
		if _, err := tx.Exec(`UPDATE topology_links SET enabled=0, updated_at=? WHERE id=?`, now, id); err != nil {
			return TopologyLink{}, err
		}
	}
	en := 1
	if !l.Enabled {
		en = 0
	}
	res, err := tx.Exec(`
		UPDATE topology_links
		SET from_location_id=?, to_location_id=?, upstream_device_mac=?, downstream_device_mac=?, priority=?, enabled=?, updated_at=?
		WHERE id=?
	`, l.FromLocationID, l.ToLocationID, l.UpstreamDeviceMAC, l.DownstreamDeviceMAC, l.Priority, en, l.UpdatedAt, l.ID)
	if err != nil {
		return TopologyLink{}, err
	}
	aff, err := res.RowsAffected()
	if err != nil {
		return TopologyLink{}, err
	}
	if aff == 0 {
		return TopologyLink{}, ErrLinkNotFound
	}
	if err := tx.Commit(); err != nil {
		return TopologyLink{}, err
	}
	return l, nil
}

// DeleteLink is a single SQL mutation and is atomic at SQLite statement level.
func DeleteLink(db *sql.DB, id string) error {
	id = strings.TrimSpace(id)
	if id == "" {
		return ErrInvalidLink
	}
	res, err := db.Exec(`DELETE FROM topology_links WHERE id = ?`, id)
	if err != nil {
		return err
	}
	aff, _ := res.RowsAffected()
	if aff == 0 {
		return ErrLinkNotFound
	}
	return nil
}

func GetLinkByID(db *sql.DB, id string) (*TopologyLink, error) {
	id = strings.TrimSpace(id)
	if id == "" {
		return nil, ErrInvalidLink
	}
	row := db.QueryRow(`
		SELECT id, from_location_id, to_location_id, upstream_device_mac, downstream_device_mac,
		       priority, enabled, created_at, updated_at
		FROM topology_links WHERE id = ?
	`, id)
	var l TopologyLink
	var up, down sql.NullString
	var enabledInt int
	if err := row.Scan(&l.ID, &l.FromLocationID, &l.ToLocationID, &up, &down, &l.Priority, &enabledInt, &l.CreatedAt, &l.UpdatedAt); err != nil {
		return nil, err
	}
	if up.Valid {
		v := strings.TrimSpace(up.String)
		l.UpstreamDeviceMAC = &v
	}
	if down.Valid {
		v := strings.TrimSpace(down.String)
		l.DownstreamDeviceMAC = &v
	}
	l.Enabled = enabledInt != 0
	return &l, nil
}
