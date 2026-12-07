package api

import (
	"database/sql"
	"strconv"
	"strings"
	"time"

	"discoverypro/internal/incidents"
	"discoverypro/internal/trusted"
)

// Telegram message templates (Foundation). Kept intentionally simple and safe.
// Supported placeholders:
//  - {{incident.id}}, {{incident.title}}, {{incident.severity}}, {{incident.root_cause}}, {{incident.status}}, {{incident.time}}
//  - {{device.mac}}, {{device.name}}, {{device.ip}}, {{device.location}}, {{device.firmware}}
//  - {{impact.devices}}, {{impact.locations}}

const defaultTelegramTemplateCreated = "🚨 Incident detected\n\n" +
	"Device: {{device.name}}\n" +
	"MAC: {{device.mac}}\n" +
	"IP: {{device.ip}}\n" +
	"Location: {{device.location}}\n" +
	"Firmware: {{device.firmware}}\n\n" +
	"Incident: {{incident.title}}\n" +
	"Severity: {{incident.severity}}\n" +
	"Root: {{incident.root_cause}}\n\n" +
	"Impact:\n" +
	"- Devices: {{impact.devices}}\n" +
	"- Locations: {{impact.locations}}"

const defaultTelegramTemplateResolved = "✅ Incident resolved\n\n" +
	"Device: {{device.name}}\n" +
	"MAC: {{device.mac}}\n" +
	"Location: {{device.location}}\n\n" +
	"Incident: {{incident.title}}\n" +
	"Severity: {{incident.severity}}\n" +
	"Root: {{incident.root_cause}}\n\n" +
	"Impact:\n" +
	"- Devices: {{impact.devices}}\n" +
	"- Locations: {{impact.locations}}"

func telegramPickTemplate(cfg telegramConfig, eventType string) string {
	et := strings.TrimSpace(strings.ToLower(eventType))
	if et == "incident_created" || et == "loop_started" {
		if strings.TrimSpace(cfg.MessageTemplateCreated) != "" {
			return cfg.MessageTemplateCreated
		}
		return defaultTelegramTemplateCreated
	}
	if et == "incident_resolved" || et == "loop_cleared" {
		if strings.TrimSpace(cfg.MessageTemplateResolved) != "" {
			return cfg.MessageTemplateResolved
		}
		return defaultTelegramTemplateResolved
	}
	// fallback
	if strings.TrimSpace(cfg.MessageTemplateCreated) != "" {
		return cfg.MessageTemplateCreated
	}
	return defaultTelegramTemplateCreated
}

func telegramRenderTemplate(tpl string, vars map[string]string) string {
	out := tpl
	// deterministic replacements (no regex/eval)
	for k, v := range vars {
		out = strings.ReplaceAll(out, "{{"+k+"}}", v)
	}
	// Cleanup common leftovers
	out = strings.ReplaceAll(out, "\r\n", "\n")
	out = strings.TrimSpace(out)
	// Telegram length guard handled later.
	return out
}

type telegramDeviceInfo struct {
	Mac      string
	Name     string
	IPv4     string
	Location string
	Firmware string
}

func telegramLoadDeviceInfo(db *sql.DB, mac string) telegramDeviceInfo {
	mac = strings.TrimSpace(mac)
	info := telegramDeviceInfo{Mac: mac}
	if db == nil || mac == "" {
		return info
	}

	trusted.DbMu.Lock()
	defer trusted.DbMu.Unlock()

	// trusted_devices
	_ = db.QueryRow(`SELECT COALESCE(name,''), COALESCE(ipv4,'') FROM trusted_devices WHERE mac = ?`, mac).Scan(&info.Name, &info.IPv4)

	// location group (group_type = 'location')
	var loc string
	_ = db.QueryRow(`
        SELECT COALESCE(g.name,'')
        FROM device_group_memberships m
        JOIN groups g ON g.id = m.group_id
        WHERE m.mac = ? AND g.group_type = 'location'
        ORDER BY g.name ASC
        LIMIT 1
    `, mac).Scan(&loc)
	info.Location = strings.TrimSpace(loc)

	// firmware group (group_type = 'firmware')
	var fw string
	_ = db.QueryRow(`
        SELECT COALESCE(g.name,'')
        FROM device_group_memberships m
        JOIN groups g ON g.id = m.group_id
        WHERE m.mac = ? AND g.group_type = 'firmware'
        ORDER BY g.name ASC
        LIMIT 1
    `, mac).Scan(&fw)
	info.Firmware = strings.TrimSpace(fw)

	return info
}

func telegramFindIncidentRootDevice(db *sql.DB, incidentID string) string {
	if db == nil {
		return ""
	}
	incidentID = strings.TrimSpace(incidentID)
	if incidentID == "" {
		return ""
	}
	var mac string
	// prefer role=root
	_ = db.QueryRow(`
        SELECT entity_id
        FROM incident_entities
        WHERE incident_id = ? AND entity_type = 'device' AND role = 'root'
        ORDER BY entity_id ASC
        LIMIT 1
    `, incidentID).Scan(&mac)
	mac = strings.TrimSpace(mac)
	if mac != "" {
		return mac
	}
	// fallback: first device
	_ = db.QueryRow(`
        SELECT entity_id
        FROM incident_entities
        WHERE incident_id = ? AND entity_type = 'device'
        ORDER BY entity_id ASC
        LIMIT 1
    `, incidentID).Scan(&mac)
	return strings.TrimSpace(mac)
}

func telegramIncidentImpactCounts(db *sql.DB, incidentID string) (devices int, locations int) {
	if db == nil {
		return 0, 0
	}
	incidentID = strings.TrimSpace(incidentID)
	if incidentID == "" {
		return 0, 0
	}
	// Prefer affected devices; fallback to all devices if 0.
	_ = db.QueryRow(`
        SELECT COUNT(DISTINCT entity_id)
        FROM incident_entities
        WHERE incident_id = ? AND entity_type = 'device' AND role = 'affected'
    `, incidentID).Scan(&devices)
	if devices == 0 {
		_ = db.QueryRow(`
            SELECT COUNT(DISTINCT entity_id)
            FROM incident_entities
            WHERE incident_id = ? AND entity_type = 'device'
        `, incidentID).Scan(&devices)
	}
	_ = db.QueryRow(`
        SELECT COUNT(DISTINCT entity_id)
        FROM incident_entities
        WHERE incident_id = ? AND entity_type = 'location'
    `, incidentID).Scan(&locations)
	return devices, locations
}

func telegramBuildVars(db *sql.DB, it incidents.Incident, eventType string) map[string]string {
	vars := map[string]string{}
	now := time.Now().Format(time.RFC3339)

	vars["incident.id"] = strings.TrimSpace(it.ID)
	vars["incident.title"] = strings.TrimSpace(it.Title)
	vars["incident.severity"] = strings.TrimSpace(it.Severity)
	vars["incident.root_cause"] = strings.TrimSpace(it.RootCauseKey)
	vars["incident.status"] = string(it.Status)
	vars["incident.time"] = now

	mac := telegramFindIncidentRootDevice(db, it.ID)
	di := telegramLoadDeviceInfo(db, mac)
	if strings.TrimSpace(di.Name) == "" {
		di.Name = di.Mac
	}
	vars["device.mac"] = strings.TrimSpace(di.Mac)
	vars["device.name"] = strings.TrimSpace(di.Name)
	vars["device.ip"] = strings.TrimSpace(di.IPv4)
	vars["device.location"] = strings.TrimSpace(di.Location)
	vars["device.firmware"] = strings.TrimSpace(di.Firmware)

	d, l := telegramIncidentImpactCounts(db, it.ID)
	vars["impact.devices"] = stringInt(d)
	vars["impact.locations"] = stringInt(l)

	// Basic safety: replace missing with "-"
	for k, v := range vars {
		if strings.TrimSpace(v) == "" {
			vars[k] = "-"
		}
	}
	_ = eventType
	return vars
}

func stringInt(n int) string { return strconv.Itoa(n) }
