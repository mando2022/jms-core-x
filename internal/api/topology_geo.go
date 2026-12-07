package api

import (
	"database/sql"
	"encoding/json"
	"errors"
	"math"
	"net/http"
	"strings"
	"time"

	"discoverypro/internal/audit"
	"discoverypro/internal/trusted"
)

const topologyGeoSourceManual = "manual"
const maxMercatorLatitude = 85.05112878

type topologyGeoLocation struct {
	LocationID string  `json:"location_id"`
	Name       string  `json:"name"`
	Color      string  `json:"color"`
	Latitude   float64 `json:"lat"`
	Longitude  float64 `json:"lng"`
	Source     string  `json:"source"`
	UpdatedAt  string  `json:"updated_at"`
}

type topologyGeoDevice struct {
	MAC       string  `json:"mac"`
	Name      string  `json:"name"`
	IPv4      string  `json:"ipv4"`
	Latitude  float64 `json:"lat"`
	Longitude float64 `json:"lng"`
	Source    string  `json:"source"`
	UpdatedAt string  `json:"updated_at"`
}

type topologyGeoListResponse struct {
	OK        bool                  `json:"ok"`
	Provider  string                `json:"provider"`
	Locations []topologyGeoLocation `json:"locations"`
	Devices   []topologyGeoDevice   `json:"devices"`
}

type topologyGeoMutationRequest struct {
	EntityType string  `json:"entity_type"`
	EntityID   string  `json:"entity_id"`
	Latitude   float64 `json:"lat"`
	Longitude  float64 `json:"lng"`
}

func validGeoCoordinate(lat, lng float64) bool {
	return !math.IsNaN(lat) && !math.IsNaN(lng) && !math.IsInf(lat, 0) && !math.IsInf(lng, 0) && lat >= -maxMercatorLatitude && lat <= maxMercatorLatitude && lng >= -180 && lng <= 180
}

func normalizeGeoEntityType(s string) string {
	s = strings.ToLower(strings.TrimSpace(s))
	if s == "location" || s == "device" {
		return s
	}
	return ""
}

func (s *Server) handleTopologyGeoList(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	trusted.DbMu.Lock()
	db := trusted.DB()
	trusted.DbMu.Unlock()
	if db == nil {
		writeJSON(w, http.StatusOK, topologyGeoListResponse{OK: true, Provider: "client-selected", Locations: []topologyGeoLocation{}, Devices: []topologyGeoDevice{}})
		return
	}
	locations, err := loadTopologyGeoLocations(db)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"ok": false, "error": "geo_locations_read_failed"})
		return
	}
	devices, err := loadTopologyGeoDevices(db)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"ok": false, "error": "geo_devices_read_failed"})
		return
	}
	writeJSON(w, http.StatusOK, topologyGeoListResponse{OK: true, Provider: "client-selected", Locations: locations, Devices: devices})
}

func loadTopologyGeoLocations(db *sql.DB) ([]topologyGeoLocation, error) {
	rows, err := db.Query(`
		SELECT gg.location_id, g.name, g.color, gg.latitude, gg.longitude, gg.source, gg.updated_at
		FROM topology_location_geo gg
		JOIN groups g ON g.id=gg.location_id
		WHERE lower(g.group_type)='location'
		ORDER BY lower(g.name), gg.location_id
	`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []topologyGeoLocation{}
	for rows.Next() {
		var v topologyGeoLocation
		if err := rows.Scan(&v.LocationID, &v.Name, &v.Color, &v.Latitude, &v.Longitude, &v.Source, &v.UpdatedAt); err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, rows.Err()
}

func loadTopologyGeoDevices(db *sql.DB) ([]topologyGeoDevice, error) {
	rows, err := db.Query(`
		SELECT gg.mac, COALESCE(t.name,''), COALESCE(t.ipv4,''), gg.latitude, gg.longitude, gg.source, gg.updated_at
		FROM topology_device_geo gg
		JOIN trusted_devices t ON lower(t.mac)=lower(gg.mac)
		ORDER BY lower(COALESCE(t.name,'')), lower(gg.mac)
	`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []topologyGeoDevice{}
	for rows.Next() {
		var v topologyGeoDevice
		if err := rows.Scan(&v.MAC, &v.Name, &v.IPv4, &v.Latitude, &v.Longitude, &v.Source, &v.UpdatedAt); err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, rows.Err()
}

func (s *Server) handleTopologyGeoUpsert(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	var req topologyGeoMutationRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "invalid_json"})
		return
	}
	req.EntityType = normalizeGeoEntityType(req.EntityType)
	req.EntityID = strings.TrimSpace(req.EntityID)
	if req.EntityType == "" || req.EntityID == "" || !validGeoCoordinate(req.Latitude, req.Longitude) {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "invalid_geo_point"})
		return
	}

	trusted.DbMu.Lock()
	db := trusted.DB()
	trusted.DbMu.Unlock()
	if db == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]any{"ok": false, "error": "trusted_db_not_ready"})
		return
	}

	canonicalID, before, err := canonicalGeoEntityAndSnapshot(db, req.EntityType, req.EntityID)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			writeJSON(w, http.StatusNotFound, map[string]any{"ok": false, "error": "geo_entity_not_found"})
			return
		}
		writeJSON(w, http.StatusInternalServerError, map[string]any{"ok": false, "error": "geo_entity_lookup_failed"})
		return
	}

	now := time.Now().UTC().Format(time.RFC3339)
	var result sql.Result
	if req.EntityType == "location" {
		result, err = db.Exec(`
			INSERT INTO topology_location_geo(location_id,latitude,longitude,source,updated_at)
			SELECT ?,?,?,?,? WHERE EXISTS(SELECT 1 FROM groups WHERE id=? AND lower(group_type)='location')
			ON CONFLICT(location_id) DO UPDATE SET latitude=excluded.latitude,longitude=excluded.longitude,source=excluded.source,updated_at=excluded.updated_at
		`, canonicalID, req.Latitude, req.Longitude, topologyGeoSourceManual, now, canonicalID)
	} else {
		result, err = db.Exec(`
			INSERT INTO topology_device_geo(mac,latitude,longitude,source,updated_at)
			SELECT ?,?,?,?,? WHERE EXISTS(SELECT 1 FROM trusted_devices WHERE lower(mac)=lower(?))
			ON CONFLICT(mac) DO UPDATE SET latitude=excluded.latitude,longitude=excluded.longitude,source=excluded.source,updated_at=excluded.updated_at
		`, canonicalID, req.Latitude, req.Longitude, topologyGeoSourceManual, now, canonicalID)
	}
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"ok": false, "error": "geo_save_failed"})
		return
	}
	if affected, countErr := result.RowsAffected(); countErr != nil || affected == 0 {
		writeJSON(w, http.StatusNotFound, map[string]any{"ok": false, "error": "geo_entity_not_found"})
		return
	}
	after := map[string]any{"entity_type": req.EntityType, "entity_id": canonicalID, "lat": req.Latitude, "lng": req.Longitude, "source": topologyGeoSourceManual, "updated_at": now}
	_ = audit.Emit(db, audit.Event{EntityType: "topology_geo", EntityID: req.EntityType + ":" + canonicalID, Action: "upsert", Before: before, After: after, Meta: map[string]any{"source": "api", "endpoint": "/api/topology/geo/upsert"}})
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "point": after})
}

func (s *Server) handleTopologyGeoDelete(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	var req topologyGeoMutationRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "invalid_json"})
		return
	}
	req.EntityType = normalizeGeoEntityType(req.EntityType)
	req.EntityID = strings.TrimSpace(req.EntityID)
	if req.EntityType == "" || req.EntityID == "" {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "invalid_geo_entity"})
		return
	}
	trusted.DbMu.Lock()
	db := trusted.DB()
	trusted.DbMu.Unlock()
	if db == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]any{"ok": false, "error": "trusted_db_not_ready"})
		return
	}
	canonicalID, before, err := canonicalGeoEntityAndSnapshot(db, req.EntityType, req.EntityID)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"ok": false, "error": "geo_entity_lookup_failed"})
		return
	}
	if canonicalID == "" {
		canonicalID = req.EntityID
	}
	if req.EntityType == "location" {
		_, err = db.Exec(`DELETE FROM topology_location_geo WHERE location_id=?`, canonicalID)
	} else {
		_, err = db.Exec(`DELETE FROM topology_device_geo WHERE lower(mac)=lower(?)`, canonicalID)
	}
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"ok": false, "error": "geo_delete_failed"})
		return
	}
	_ = audit.Emit(db, audit.Event{EntityType: "topology_geo", EntityID: req.EntityType + ":" + canonicalID, Action: "delete", Before: before, After: nil, Meta: map[string]any{"source": "api", "endpoint": "/api/topology/geo/delete"}})
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func canonicalGeoEntityAndSnapshot(db *sql.DB, entityType, entityID string) (string, any, error) {
	if entityType == "location" {
		var canonical string
		if err := db.QueryRow(`SELECT id FROM groups WHERE id=? AND lower(group_type)='location'`, entityID).Scan(&canonical); err != nil {
			return "", nil, err
		}
		var lat, lng float64
		var source, updated string
		var before any
		if err := db.QueryRow(`SELECT latitude,longitude,source,updated_at FROM topology_location_geo WHERE location_id=?`, canonical).Scan(&lat, &lng, &source, &updated); err == nil {
			before = map[string]any{"entity_type": entityType, "entity_id": canonical, "lat": lat, "lng": lng, "source": source, "updated_at": updated}
		}
		return canonical, before, nil
	}
	var canonical string
	if err := db.QueryRow(`SELECT mac FROM trusted_devices WHERE lower(mac)=lower(?)`, entityID).Scan(&canonical); err != nil {
		return "", nil, err
	}
	var lat, lng float64
	var source, updated string
	var before any
	if err := db.QueryRow(`SELECT latitude,longitude,source,updated_at FROM topology_device_geo WHERE lower(mac)=lower(?)`, canonical).Scan(&lat, &lng, &source, &updated); err == nil {
		before = map[string]any{"entity_type": entityType, "entity_id": canonical, "lat": lat, "lng": lng, "source": source, "updated_at": updated}
	}
	return canonical, before, nil
}
