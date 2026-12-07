package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	"discoverypro/internal/appdata"
	"discoverypro/internal/audit"
	"discoverypro/internal/auth"
	"discoverypro/internal/backup"
	"discoverypro/internal/deviceactions"
	"discoverypro/internal/discovery"
	"discoverypro/internal/groups"
	"discoverypro/internal/licensing"
	"discoverypro/internal/maintenance"
	"discoverypro/internal/merge"
	"discoverypro/internal/pingx"
	"discoverypro/internal/product"
	"discoverypro/internal/settings"
	"discoverypro/internal/sniffer"
	"discoverypro/internal/traffic"
	"discoverypro/internal/trusted"
	"discoverypro/internal/webui"
)

// resolvePingDBPath returns the canonical Core-X ping database path.
// The appdata resolver also anchors trusted/auth/backup to the same directory
// and preserves existing JMS_PING_DB_PATH / PING_DB_PATH overrides.
func resolvePingDBPath() string {
	layout, err := appdata.Prepare()
	if err != nil {
		log.Println("Core-X data directory preparation error:", err)
		return appdata.Resolve().PingDBPath
	}
	return layout.PingDBPath
}

// mustGetSettingWithDefault reads a KV setting from ping_settings.
// If missing, it persists and returns the provided default.
func mustGetSettingWithDefault(db *pingx.DB, key, def string) string {
	if db == nil {
		return def
	}
	v, err := db.GetSetting(key)
	if err == nil {
		return v
	}
	// Persist default to make behavior explicit.
	_ = db.SetSetting(key, def)
	return def
}

type Server struct {
	// Router remains the original exported *http.ServeMux contract for source
	// compatibility. The official server entry point calls ServeHTTP below,
	// which wraps this mux with the control-plane maintenance/security gate.
	Router *http.ServeMux

	controlPlane controlPlaneGate
	httpHandler  *controlPlaneMux

	AuthStore *auth.Store
	Sessions  *auth.SessionManager

	License          *licensing.Manager
	licenseEnforce   bool
	licenseInitError string

	// StartedAt is used for uptime reporting (Dashboard).
	// Additive: does not affect existing behavior.
	StartedAt      time.Time
	restoreRestart func()

	// Automation state (Phase 4.0+): in-memory timers for policy evaluation.
	autoMu sync.Mutex
	// key: root-cause group key (alerts.AlertGroup.Key)
	autoFirstSeen map[string]time.Time
	// key: root_cause_key (e.g., "group:<key>") to last time we wrote a cooldown suppression event.
	autoCooldownNoted map[string]time.Time

	loginMu       sync.Mutex
	loginFailures map[string]loginFailureState
}

func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if s == nil || s.httpHandler == nil {
		http.Error(w, "service unavailable", http.StatusServiceUnavailable)
		return
	}
	if s.shouldBlockForLicense(r) {
		s.writeLicenseBlocked(w)
		return
	}
	s.httpHandler.ServeHTTP(w, r)
}

// SetRestoreRestart registers the real process supervisor before serving HTTP.
func (s *Server) SetRestoreRestart(restart func()) { s.restoreRestart = restart }

func NewServer() *Server {
	if err := trusted.InitDB(); err != nil {
		log.Println("Trusted DB init error:", err)
	}
	if trusted.DB() != nil {
		if err := traffic.EnsureSchema(trusted.DB()); err != nil {
			log.Println("Traffic monitoring schema error:", err)
		}
		if err := maintenance.Recover(trusted.DB()); err != nil {
			log.Println("Maintenance recovery error:", err)
		}
		if err := deviceactions.MigrateLegacyActionData(trusted.DB()); err != nil {
			log.Println("Device action migration error:", err)
		}
		if err := deviceactions.MarkRunningBatchesInterruptedV20(trusted.DB()); err != nil {
			log.Println("Device action batch recovery error:", err)
		}
		if err := deviceactions.ReconcileInterruptedSingles(trusted.DB()); err != nil {
			log.Println("Device action single-job recovery error:", err)
		}
	}

	s := &Server{
		Router:            http.NewServeMux(),
		StartedAt:         time.Now(),
		autoFirstSeen:     map[string]time.Time{},
		autoCooldownNoted: map[string]time.Time{},
		loginFailures:     map[string]loginFailureState{},
	}
	s.httpHandler = wrapControlPlaneMux(s.Router, &s.controlPlane)
	s.Router.HandleFunc("GET /api/system/runtime", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, map[string]string{"started_at": s.StartedAt.UTC().Format(time.RFC3339Nano)})
	})

	// P0-D repairs the legacy severity downgrade in-place. It is idempotent and
	// only touches old Incident-created inbox rows whose incident severity can be
	// matched unambiguously from the persisted incident ID in the body.
	if db := trusted.DB(); db != nil {
		if err := notificationsInitializeSourceBaseline(db); err != nil {
			log.Println("Notification source baseline error:", err)
		}
		if n, err := notificationsRepairLegacyIncidentSeverities(db); err != nil {
			log.Println("Notification severity repair error:", err)
		} else if n > 0 {
			log.Printf("Notification severity repair updated %d legacy inbox rows", n)
		}
	}

	// Auth store (username/password) and sessions.
	// Stored under the same data directory as ping.db for predictable backups.
	dbPath := resolvePingDBPath()
	dataDir := filepath.Dir(dbPath)

	if st, err := auth.NewStore(dataDir); err != nil {
		log.Println("Auth store init error:", err)
	} else {
		s.AuthStore = st
		s.Sessions = auth.NewSessionManager(st)
	}

	// REV23 licensing foundation. Source/dev builds remain non-enforcing unless
	// explicit lab configuration is enabled. Official production builds embed the
	// JMS server URL, public verification key and enforcement bit with ldflags so
	// normal environment-variable edits cannot replace the trust root or bypass it.
	licenseCfg := licensing.ConfigFromEnv(dataDir, product.Version)
	s.licenseEnforce = licenseCfg.Enforce
	if lm, err := licensing.NewManager(licenseCfg); err != nil {
		s.licenseInitError = err.Error()
		log.Println("License manager init error:", err)
	} else {
		s.License = lm
		lm.StartRefreshLoop(context.Background())
	}

	// Serve static frontend
	s.Router.Handle("/", webui.Handler("./frontend-v2/dist", "./web"))

	// Users Management API (Admin)
	s.Router.HandleFunc("/api/users/list", recoverWrap(s.requireAdmin(s.handleUsersList)))
	s.Router.HandleFunc("/api/users/create", recoverWrap(s.requireAdmin(s.handleUsersCreate)))
	s.Router.HandleFunc("/api/users/set_disabled", recoverWrap(s.requireAdmin(s.handleUsersSetDisabled)))
	s.Router.HandleFunc("/api/users/set_role", recoverWrap(s.requireAdmin(s.handleUsersSetRole)))

	// License API. Status remains available while execution is locked so an
	// authenticated administrator can diagnose and renew the installation.
	s.Router.HandleFunc("/api/license/status", recoverWrap(s.requireAuthenticated(s.handleLicenseStatus)))
	s.Router.HandleFunc("/api/license/activate", recoverWrap(s.requireAdmin(s.handleLicenseActivate)))
	s.Router.HandleFunc("/api/license/refresh", recoverWrap(s.requireAdmin(s.handleLicenseRefresh)))

	// Auth API
	s.Router.HandleFunc("/api/auth/me", recoverWrap(s.handleAuthMe))
	s.Router.HandleFunc("/api/auth/login", recoverWrap(s.handleAuthLogin))
	s.Router.HandleFunc("/api/auth/logout", recoverWrap(s.handleAuthLogout))
	s.Router.HandleFunc("/api/auth/change_password", recoverWrap(s.handleAuthChangePassword))
	s.Router.HandleFunc("/api/auth/bootstrap", recoverWrap(s.handleAuthBootstrap))

	// LLDP API
	s.Router.HandleFunc("/api/devices", recoverWrap(s.requireRole([]string{"admin", "operator", "viewer"}, s.handleDevices)))
	// Unified announcement discovery (UBNT + MNDP + LLDP + CDP + SSDP)
	s.Router.HandleFunc("/api/devices/announced", recoverWrap(s.requireRole([]string{"admin", "operator", "viewer"}, s.handleAnnouncedDevices)))
	//Merge
	s.Router.HandleFunc("/api/devices/merged", recoverWrap(s.requireRole([]string{"admin", "operator", "viewer"}, s.handleMergedDevices)))
	// Interfaces
	s.Router.HandleFunc("/api/interfaces", recoverWrap(s.requireRole([]string{"admin", "operator", "viewer"}, s.handleInterfaces)))

	// Traffic Monitoring — device-centric and restricted to existing Managed Devices.
	s.Router.HandleFunc("/api/traffic/devices", recoverWrap(s.requireAuthenticated(s.handleTrafficDevices)))
	s.Router.HandleFunc("/api/traffic/device", recoverWrap(s.requireByMethod([]string{"admin", "operator", "viewer"}, []string{"admin", "operator"}, s.handleTrafficDevice)))
	s.Router.HandleFunc("/api/traffic/interfaces", recoverWrap(s.requireByMethod([]string{"admin", "operator", "viewer"}, []string{"admin", "operator"}, s.handleTrafficInterfaces)))
	s.Router.HandleFunc("/api/traffic/interfaces/live", recoverWrap(s.requireAuthenticated(s.handleTrafficLiveInterfaces)))
	s.Router.HandleFunc("/api/traffic/poll", recoverWrap(s.requireRole([]string{"admin", "operator"}, s.handleTrafficPoll)))
	s.Router.HandleFunc("/api/traffic/summary", recoverWrap(s.requireAuthenticated(s.handleTrafficSummary)))

	// UBNT API
	s.Router.HandleFunc("/api/ubnt-devices", recoverWrap(s.requireRole([]string{"admin", "operator", "viewer"}, s.handleUbntDevices)))

	// Silent device Search/Scan (Core-X fingerprint path; intentionally separate from announcement discovery)
	s.Router.HandleFunc("/api/discovery/networks", recoverWrap(s.requireRole([]string{"admin", "operator", "viewer"}, s.handleDiscoveryNetworks)))
	s.Router.HandleFunc("/api/discovery/scan", recoverWrap(s.requireRole([]string{"admin", "operator"}, s.handleDiscoveryScan)))

	// Dashboard (Foundation; Optional/Beta)
	// Feature flag: DASHBOARD_ENABLED=1
	s.Router.HandleFunc("/api/dashboard/summary", recoverWrap(s.requireRole([]string{"admin", "operator", "viewer"}, s.handleDashboardSummary)))
	s.Router.HandleFunc("/api/dashboard/operations", recoverWrap(s.requireRole([]string{"admin", "operator", "viewer"}, s.handleDashboardOperations)))
	// Dashboard: Online series (server-side timeline)
	s.Router.HandleFunc("/api/dashboard/online_series", recoverWrap(s.requireAuthenticated(s.handleDashboardOnlineSeries)))
	// Device-level network map (Technology) (Optional/Beta)
	// Feature flag: DASHBOARD_TECH_ENABLED=1
	s.Router.HandleFunc("/api/dashboard/technology", recoverWrap(s.requireRole([]string{"admin", "operator", "viewer"}, s.handleDashboardTechnology)))

	// Trusted API
	s.Router.HandleFunc("/api/trusted/list", recoverWrap(s.requireRole([]string{"admin", "operator", "viewer"}, s.handleTrustedList)))
	s.Router.HandleFunc("/api/trusted/add", recoverWrap(s.requireRole([]string{"admin", "operator"}, s.handleTrustedAdd)))
	s.Router.HandleFunc("/api/trusted/remove", recoverWrap(s.requireRole([]string{"admin", "operator"}, s.handleTrustedRemove)))
	s.Router.HandleFunc("/api/trusted/comment", recoverWrap(s.requireRole([]string{"admin", "operator"}, s.handleTrustedComment)))
	s.Router.HandleFunc("/api/trusted/add_manual", recoverWrap(s.requireRole([]string{"admin", "operator"}, s.handleTrustedAddManual)))
	// v2 upsert (atomic + mandatory role/location)
	s.Router.HandleFunc("/api/trusted/upsert_v2", recoverWrap(s.requireRole([]string{"admin", "operator"}, s.handleTrustedUpsertV2)))
	s.Router.HandleFunc("/api/trusted/group/delete", recoverWrap(s.requireRole([]string{"admin", "operator"}, s.handleTrustedGroupDelete)))
	// update GROUP
	s.Router.HandleFunc("/api/trusted/update-group", recoverWrap(s.requireRole([]string{"admin", "operator"}, handleTrustedUpdateGroup)))
	s.Router.HandleFunc("/api/trusted/memberships/replace", recoverWrap(s.requireRole([]string{"admin", "operator"}, handleTrustedMembershipsReplace)))

	// Managed Device Actions / Reboot (V1.8-native redesign).
	// Action methods come only from the device's existing Firmware Group capability; no live family guessing is performed.
	s.Router.HandleFunc("/api/maintenance/backup", recoverWrap(s.requireAdmin(s.handleMaintenanceBackup)))
	s.Router.HandleFunc("/api/maintenance/summary", recoverWrap(s.requireAuthenticated(s.handleMaintenanceSummary)))
	s.Router.HandleFunc("/api/maintenance/overview", recoverWrap(s.requireAuthenticated(s.handleMaintenanceOverview)))
	s.Router.HandleFunc("/api/maintenance/job", recoverWrap(s.requireAuthenticated(s.handleMaintenanceJob)))
	s.Router.HandleFunc("/api/maintenance/evidence", recoverWrap(s.requireAuthenticated(s.handleMaintenanceEvidence)))
	s.Router.HandleFunc("/api/maintenance/review", recoverWrap(s.requireOperator(s.supportWrite(s.handleMaintenanceReview))))
	s.Router.HandleFunc("/api/maintenance/start", recoverWrap(s.requireAdmin(s.supportWrite(s.handleMaintenanceStart))))

	s.Router.HandleFunc("/api/device-actions/reboot/profiles", recoverWrap(s.requireOperator(s.handleRebootProfiles)))
	s.Router.HandleFunc("/api/device-actions/reboot/preset", recoverWrap(s.requireAdmin(s.handleRebootPreset)))
	s.Router.HandleFunc("/api/device-actions/ssh-host-key", recoverWrap(s.requireAdmin(s.handleSSHHostKey)))
	s.Router.HandleFunc("/api/device-actions/https-cert-key", recoverWrap(s.requireAdmin(s.handleHTTPSCertKey)))
	s.Router.HandleFunc("/api/device-actions/group-capability", recoverWrap(s.requireAdmin(s.handleGroupActionCapability)))
	s.Router.HandleFunc("/api/device-actions/group-credentials", recoverWrap(s.requireAdmin(s.handleGroupActionCredentials)))
	s.Router.HandleFunc("/api/device-actions/group-config", recoverWrap(s.requireAdmin(s.handleGroupActionConfigAtomic)))
	s.Router.HandleFunc("/api/device-actions/reboot/capability", recoverWrap(s.requireOperator(s.handleRebootCapabilityV2)))
	s.Router.HandleFunc("/api/device-actions/credentials", recoverWrap(s.requireOperator(s.handleDeviceActionCredential)))
	s.Router.HandleFunc("/api/device-actions/reboot/preflight", recoverWrap(s.requireOperator(s.handleRebootPreflight)))
	s.Router.HandleFunc("/api/device-actions/reboot/start", recoverWrap(s.requireOperator(s.handleRebootStartV2)))
	s.Router.HandleFunc("/api/device-actions/reboot/status", recoverWrap(s.requireOperator(s.handleRebootStatusV2)))
	s.Router.HandleFunc("/api/device-actions/reboot/history", recoverWrap(s.requireOperator(s.handleRebootHistoryV2)))
	s.Router.HandleFunc("/api/device-actions/reboot/bulk/start", recoverWrap(s.requireOperator(s.handleBulkRebootStart)))
	s.Router.HandleFunc("/api/device-actions/reboot/bulk/status", recoverWrap(s.requireOperator(s.handleBulkRebootStatus)))
	s.Router.HandleFunc("/api/device-actions/reboot/bulk/cancel", recoverWrap(s.requireOperator(s.handleBulkRebootCancel)))
	s.Router.HandleFunc("/api/device-actions/reboot/bulk/recent", recoverWrap(s.requireOperator(s.handleRecentRebootBatches)))
	s.Router.HandleFunc("/api/device-actions/reboot/auto", recoverWrap(s.requireAdmin(s.handleAutoRebootSettings)))

	s.Router.HandleFunc("/api/device-actions/operations", recoverWrap(s.requireAuthenticated(s.handleRebootOperations)))
	s.Router.HandleFunc("/api/device-actions/access/check", recoverWrap(s.requireOperator(s.handleAccessCheck)))

	// Health / Integrity (read-only)
	s.Router.HandleFunc("/api/health/integrity", recoverWrap(s.requireAdmin(s.handleHealthIntegrity)))
	s.Router.HandleFunc("/api/health/repair", recoverWrap(s.requireRole([]string{"admin"}, s.handleHealthRepair)))

	// Notifications (Stable foundation; ops-toggle)
	if notificationsEnabled() {
		s.Router.HandleFunc("/api/notifications/settings", recoverWrap(s.requireAdmin(s.handleNotificationsSettings)))
		s.Router.HandleFunc("/api/notifications/inbox", recoverWrap(s.requireAdmin(s.handleNotificationsInbox)))
		s.Router.HandleFunc("/api/notifications/inbox/count", recoverWrap(s.requireAuthenticated(s.handleNotificationsInboxCount)))
		s.Router.HandleFunc("/api/notifications/inbox/read", recoverWrap(s.requireAdmin(s.handleNotificationsInboxRead)))
		s.Router.HandleFunc("/api/notifications/inbox/unread", recoverWrap(s.requireAdmin(s.handleNotificationsInboxUnread)))
		s.Router.HandleFunc("/api/notifications/inbox/read_all", recoverWrap(s.requireAdmin(s.handleNotificationsInboxReadAll)))
		s.Router.HandleFunc("/api/notifications/delivery/status", recoverWrap(s.requireAdmin(s.handleNotificationsDeliveryStatus)))
		s.Router.HandleFunc("/api/notifications/delivery/queue", recoverWrap(s.requireAdmin(s.handleNotificationsDeliveryQueue)))
		s.Router.HandleFunc("/api/notifications/delivery/retry", recoverWrap(s.requireAdmin(s.handleNotificationsDeliveryRetry)))
		s.Router.HandleFunc("/api/notifications/delivery/dead-letter", recoverWrap(s.requireAdmin(s.handleNotificationsDeliveryDeadLetter)))
		// Dev-only helper to generate a test notification (DEV_MODE only)
		if devModeEnabled() {
			s.Router.HandleFunc("/api/dev/notifications/test", recoverWrap(s.requireAdmin(s.handleDevNotificationsTest)))
		}
		// Telegram channel (Global) - optional
		if telegramEnabled() {
			s.Router.HandleFunc("/api/notifications/telegram/config", recoverWrap(s.requireAdmin(s.handleTelegramConfig)))
			s.Router.HandleFunc("/api/notifications/telegram/test", recoverWrap(s.requireAdmin(s.handleTelegramTest)))
		}
	}
	// Groups API
	s.Router.HandleFunc("/api/groups/list", recoverWrap(s.requireAuthenticated(s.handleGroupsList)))
	s.Router.HandleFunc("/api/groups/add", recoverWrap(s.requireAdmin(s.handleGroupsAdd)))
	s.Router.HandleFunc("/api/groups/update", recoverWrap(s.requireAdmin(s.handleGroupsUpdate)))
	s.Router.HandleFunc("/api/groups/delete", recoverWrap(s.requireAdmin(s.handleGroupsDelete)))

	// Topology API (Locations Tree)
	s.Router.HandleFunc("/api/topology/links/list", recoverWrap(s.requireAuthenticated(s.handleTopologyLinksList)))
	s.Router.HandleFunc("/api/topology/links/add", recoverWrap(s.requireRole([]string{"admin", "operator"}, s.handleTopologyLinksAdd)))
	s.Router.HandleFunc("/api/topology/links/update", recoverWrap(s.requireRole([]string{"admin", "operator"}, s.handleTopologyLinksUpdate)))
	s.Router.HandleFunc("/api/topology/links/delete", recoverWrap(s.requireRole([]string{"admin", "operator"}, s.handleTopologyLinksDelete)))
	s.Router.HandleFunc("/api/topology/devices/links", recoverWrap(s.requireAuthenticated(s.handleTopologyDeviceLinksList)))
	s.Router.HandleFunc("GET /api/topology/branch-outages", recoverWrap(s.requireAuthenticated(s.handleTopologyBranchOutages)))
	s.Router.HandleFunc("/api/topology/devices/parent", recoverWrap(s.requireRole([]string{"admin", "operator"}, s.handleTopologyDeviceParent)))
	s.Router.HandleFunc("/api/topology/locations/tree", recoverWrap(s.requireAuthenticated(s.handleTopologyLocationsTree)))
	// Sprint: explainability (devices + trace)
	s.Router.HandleFunc("/api/topology/locations/devices", recoverWrap(s.requireAuthenticated(s.handleTopologyLocationDevices)))
	s.Router.HandleFunc("/api/topology/locations/trace", recoverWrap(s.requireAuthenticated(s.handleTopologyLocationTrace)))
	s.Router.HandleFunc("/api/topology/locations/timeline", recoverWrap(s.requireAuthenticated(s.handleTopologyLocationTimeline)))
	// Dual Network Map geo metadata (OpenStreetMap-compatible, no API key required).
	s.Router.HandleFunc("/api/topology/geo/list", recoverWrap(s.requireAuthenticated(s.handleTopologyGeoList)))
	s.Router.HandleFunc("/api/topology/geo/upsert", recoverWrap(s.requireRole([]string{"admin", "operator"}, s.handleTopologyGeoUpsert)))
	s.Router.HandleFunc("/api/topology/geo/delete", recoverWrap(s.requireRole([]string{"admin", "operator"}, s.handleTopologyGeoDelete)))

	// ---- Audit / Change History (Foundation) ----
	s.Router.HandleFunc("/api/audit", recoverWrap(s.requireAdmin(s.handleAuditList)))
	s.Router.HandleFunc("/api/audit/config", recoverWrap(s.requireAdmin(s.handleAuditConfigGet)))
	// Optional admin operations (disabled by default)
	if auditAdminEnabled() {
		s.Router.HandleFunc("/api/admin/audit/config", recoverWrap(s.requireAdmin(s.handleAdminAuditConfigPut)))
		s.Router.HandleFunc("/api/admin/audit/purge", recoverWrap(s.requireAdmin(s.handleAdminAuditPurge)))
		s.Router.HandleFunc("/api/admin/audit/clear", recoverWrap(s.requireAdmin(s.handleAdminAuditClear)))
	}
	// Optional: Retention / purge loop (best-effort; Additive only)
	s.startAuditRetentionLoop()

	// Alert Readiness (rules + preview) – does NOT send alerts, only computes candidates
	s.Router.HandleFunc("/api/alerts/readiness/now", recoverWrap(s.requireAuthenticated(s.handleAlertsReadinessNow)))
	s.Router.HandleFunc("/api/alerts/readiness/rules", recoverWrap(s.requireAdmin(s.handleAlertsReadinessRules)))
	// Alert Policies (Readiness) – store/filter candidate generation
	s.Router.HandleFunc("/api/alerts/policies/get", recoverWrap(s.requireAdmin(s.handleAlertPoliciesGet)))
	s.Router.HandleFunc("/api/alerts/policies/set", recoverWrap(s.requireAdmin(s.handleAlertPoliciesSet)))

	// Incidents (Phase 2) – persistent, lifecycle-managed incidents.
	s.Router.HandleFunc("/api/incidents/list", recoverWrap(s.requireAuthenticated(s.handleIncidentsList)))
	s.Router.HandleFunc("/api/incidents/get", recoverWrap(s.requireAuthenticated(s.handleIncidentsGet)))
	s.Router.HandleFunc("/api/incidents/create", recoverWrap(s.requireRole([]string{"admin", "operator"}, s.handleIncidentsCreate)))
	s.Router.HandleFunc("/api/incidents/ack", recoverWrap(s.requireRole([]string{"admin", "operator"}, s.handleIncidentsAck)))
	s.Router.HandleFunc("/api/incidents/resolve", recoverWrap(s.requireRole([]string{"admin", "operator"}, s.handleIncidentsResolve)))
	s.Router.HandleFunc("/api/incidents/comment", recoverWrap(s.requireRole([]string{"admin", "operator"}, s.handleIncidentsComment)))

	// Ping API // legacy ping endpoint (kept for backward compatibility)
	s.Router.HandleFunc("/api/ping", recoverWrap(s.requireOperator(s.handlePing)))

	// System Backup & Restore
	s.Router.HandleFunc("/api/system/backup/create", recoverWrap(s.requireAdmin(s.handleSystemBackupCreate)))
	s.Router.HandleFunc("/api/system/restore/upload", recoverWrap(s.requireAdmin(s.handleSystemRestoreUpload)))

	// ---- Ping System (v2) ----
	pingDBPath := resolvePingDBPath()
	if err := os.MkdirAll(filepath.Dir(pingDBPath), 0o755); err != nil {
		log.Println("Ping DB dir create error:", err)
	}
	pingDB, err := pingx.OpenSQLite(pingDBPath)
	if err != nil {
		log.Println("Ping DB open error:", err)
	}

	var pv2 *PingV2
	if err == nil {
		PingDB = pingDB
		eng := pingx.NewEngine(pingDB)
		// IMPORTANT: Load persisted profile immediately so /api/ping/profile reflects DB state
		// even when the ping engine hasn't been started yet.
		eng.LoadProfileFromDB()

		// Engine startup policy (persisted in ping_settings)
		// Values:
		//   - "autostart" : start engine automatically on boot
		//   - "manual"    : do not start automatically; user controls start/stop
		//   - "disabled"  : keep stopped on boot (UI should prevent start)
		startupMode := strings.TrimSpace(strings.ToLower(mustGetSettingWithDefault(pingDB, "engine_startup_mode", "autostart")))
		allowed, _, _ := s.licenseExecutionAllowed(time.Now())
		if allowed && startupMode == "autostart" {
			eng.Start()
		}
		pv2 = &PingV2{
			Engine: eng,
			DB:     pingDB,
		}

		PingV2Global = pv2
		s.startLicensedMonitoring(pv2, !allowed && startupMode == "autostart")

		// If engine started automatically, immediately register trusted devices (MAC+IPv4) so health can be computed.
		if startupMode == "autostart" {
			if n, err := pv2.refreshFromTrusted(); err == nil {
				log.Println("[pingx] registered trusted devices:", n)
			} else {
				log.Println("[pingx] refreshFromTrusted error:", err)
			}
		}
	} else {
		// Keep routes registered even if Ping DB is unavailable.
		pv2 = &PingV2{
			Engine: nil,
			DB:     nil,
		}
	}

	s.Router.HandleFunc("/api/ping/status", recoverWrap(s.requireAuthenticated(pv2.handleStatus)))
	s.Router.HandleFunc("/api/ping/start", recoverWrap(s.requireRole([]string{"admin", "operator"}, pv2.handleStart)))
	s.Router.HandleFunc("/api/ping/stop", recoverWrap(s.requireRole([]string{"admin", "operator"}, pv2.handleStop)))
	s.Router.HandleFunc("/api/ping/debug/scheduler", recoverWrap(s.requireAuthenticated(pv2.handleDebugScheduler)))
	s.Router.HandleFunc("/api/ping/profile", recoverWrap(s.requireAuthenticated(pv2.handleProfile)))

	// Role-safe patch endpoints (C: Contract)
	s.Router.HandleFunc("/api/ping/profile/role", recoverWrap(s.requireAdmin(pv2.handleRolePatch)))
	s.Router.HandleFunc("/api/ping/profile/role/reset", recoverWrap(s.requireAdmin(pv2.handleRoleReset)))
	s.Router.HandleFunc("/api/ping/profile/role/add", recoverWrap(s.requireAdmin(pv2.handleRoleAdd)))
	s.Router.HandleFunc("/api/ping/profile/role/delete", recoverWrap(s.requireAdmin(pv2.handleRoleDelete)))
	// Probe policies (ICMP/TCP/HTTP) are operational monitoring settings and
	// remain Admin-only. This activates the existing ping_policies contract.
	s.Router.HandleFunc("/api/ping/policies", recoverWrap(s.requireAdmin(pv2.handleRoles)))

	s.Router.HandleFunc("/api/ping/settings", recoverWrap(s.requireAdmin(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet {
			pv2.handleSettingsGet(w, r)
			return
		}
		if r.Method == http.MethodPost {
			pv2.handleSettingsPost(w, r)
			return
		}
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
	})))

	s.Router.HandleFunc("/api/ping/devices/meta", recoverWrap(s.requireByMethod(
		[]string{"admin", "operator", "viewer"},
		[]string{"admin", "operator"},
		func(w http.ResponseWriter, r *http.Request) {
			if r.Method == http.MethodGet {
				pv2.handleMetaList(w, r)
				return
			}
			if r.Method == http.MethodPost {
				pv2.handleMetaUpsert(w, r)
				return
			}
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		},
	)))

	s.Router.HandleFunc("/api/ping/health/summary", recoverWrap(s.requireAuthenticated(pv2.handleHealthSummary)))
	s.Router.HandleFunc("/api/ping/live/once", recoverWrap(s.requireOperator(pv2.handleLiveOnce)))

	// Alert mute (device-level)
	s.Router.HandleFunc("/api/alerts/mute", recoverWrap(s.requireRole([]string{"admin", "operator"}, s.handleMuteAlerts)))
	s.Router.HandleFunc("/api/alerts/unmute", recoverWrap(s.requireRole([]string{"admin", "operator"}, s.handleUnmuteAlerts)))
	s.Router.HandleFunc("/api/alerts/mute/map", recoverWrap(s.requireAuthenticated(s.handleMuteMap)))
	s.Router.HandleFunc("/api/ping/samples", recoverWrap(s.requireAuthenticated(pv2.handleSamples)))
	s.Router.HandleFunc("/api/ping/monitor/timeline", recoverWrap(s.requireAuthenticated(pv2.handleTimeline)))
	s.Router.HandleFunc("/api/ping/devices/register", recoverWrap(s.requireRole([]string{"admin", "operator"}, pv2.handleRegisterDevices)))
	s.Router.HandleFunc("/api/ping/devices/refresh_from_trusted", recoverWrap(s.requireOperator(pv2.handleRefreshFromTrusted)))

	// legacy helper – disabled for now
	// s.Router.HandleFunc("/api/ping/devices/refresh_from_trusted", recoverWrap(s.requireOperator(pv2.handleRefreshFromTrusted)))

	// P0-D durable notification delivery worker. Producers enqueue only; this
	// worker survives Telegram/network outages through persisted retry state.
	s.startNotificationDeliveryLoop()

	// P0-D explicit AP-reported loop lifecycle. Only fresh LOOP/NORMAL reports
	// transition incidents; stale/missing announcements never imply recovery.
	s.startLoopIncidentLifecycle()

	// Phase 4.0: background evaluation loop (used by automation policies). Safe no-op if disabled.
	s.startAutoIncidentLoop()

	// Automatic all-device reboot scheduler. Disabled by default and persisted in trusted.db settings.
	s.startRebootOperations()
	s.startAutoRebootLoop()

	// Durable reconciliation keeps Inventory independent from temporary Monitoring readiness.
	s.startTrustedReconcileLoop()
	s.startTrafficMonitoringLoop()
	go s.maintenanceLoop()

	// Strong-evidence reconciliation for single actions interrupted by a Core-X restart.
	go func() {
		s.controlPlane.withRead(s.reconcileInterruptedSinglesEvidence)
	}()

	// Automation settings (Incidents) - allows UI to enable/disable and tune safe bounds.
	s.Router.HandleFunc("/api/automation/incidents/settings", recoverWrap(s.requireAdmin(s.handleAutoIncidentsSettings)))

	return s
}

// -------------------- DEVICE SNAPSHOT --------------------

func (s *Server) handleDevices(w http.ResponseWriter, r *http.Request) {
	res := sniffer.GetDevicesSnapshot()
	writeJSON(w, http.StatusOK, res)
}

func (s *Server) handleAnnouncedDevices(w http.ResponseWriter, r *http.Request) {
	res := sniffer.GetAnnouncementDevicesSnapshot()
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(res)
}

// -------------------- MERGED DEVICES --------------------

func (s *Server) handleMergedDevices(w http.ResponseWriter, r *http.Request) {
	res := merge.GetMergedDevices()
	json.NewEncoder(w).Encode(res)
}

func (s *Server) handleInterfaces(w http.ResponseWriter, r *http.Request) {
	list := sniffer.GetInterfaces()
	json.NewEncoder(w).Encode(list)
}

// -------------------- UBNT --------------------

func (s *Server) handleUbntDevices(w http.ResponseWriter, r *http.Request) {
	list := sniffer.GetUbntDevicesSnapshot()
	json.NewEncoder(w).Encode(map[string]any{"devices": list})
}

// -------------------- JMS DISCOVERY --------------------

func (s *Server) handleDiscoveryNetworks(w http.ResponseWriter, r *http.Request) {
	nets := discovery.ListNetworks()
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(nets)
}

func (s *Server) handleDiscoveryScan(w http.ResponseWriter, r *http.Request) {
	defer r.Body.Close()
	var req discovery.ScanRequest
	body, err := io.ReadAll(r.Body)
	if err != nil {
		http.Error(w, "failed to read body", http.StatusBadRequest)
		return
	}
	if len(body) > 0 {
		if err := json.Unmarshal(body, &req); err != nil {
			http.Error(w, "invalid json", http.StatusBadRequest)
			return
		}
	}

	devs, err := discovery.Scan(req)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}

	// Additive telemetry: record last successful scan time for Dashboard.
	// Best-effort: do not fail the request if settings write fails.
	if db := trusted.DB(); db != nil {
		_ = settings.Set(db, "discovery_last_run_at", time.Now().UTC().Format(time.RFC3339))
	}

	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(devs)
}

// -------------------- TRUSTED --------------------

func (s *Server) handleTrustedList(w http.ResponseWriter, r *http.Request) {
	list, err := trusted.GetAll()
	if err != nil {
		http.Error(w, err.Error(), 500)
		return
	}

	// IMPORTANT: never return null → return [] instead
	if list == nil {
		list = []trusted.DeviceInfo{}
	}

	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(list)
}

func (s *Server) handleTrustedAdd(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(r.Body)

	var dev trusted.DeviceInfo
	if err := json.Unmarshal(body, &dev); err != nil {
		http.Error(w, "Invalid JSON", 400)
		return
	}

	if dev.MAC == "" {
		http.Error(w, "MAC required", 400)
		return
	}

	if err := trusted.AddOrUpdate(dev); err != nil {
		if errors.Is(err, trusted.ErrLegacyCreateRequiresV2) || errors.Is(err, trusted.ErrManagedMembershipInvariant) {
			http.Error(w, err.Error(), http.StatusConflict)
			return
		}
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}

	w.Write([]byte(`{"ok": true}`))
}

func (s *Server) handleTrustedRemove(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(r.Body)

	var req struct {
		MAC string `json:"mac"`
	}

	if err := json.Unmarshal(body, &req); err != nil {
		http.Error(w, "Invalid JSON", 400)
		return
	}

	if req.MAC == "" {
		http.Error(w, "MAC required", 400)
		return
	}

	// Retire the in-memory monitoring lifecycle before deleting persistent
	// monitoring rows. InvalidateDevice is synchronous with guarded probe writes,
	// so once it returns an old in-flight revision cannot recreate rows after the
	// DB cascade. If the cascade fails, authoritative reconciliation below
	// restores the still-Managed device.
	monitoringInvalidated := false
	monitoringDeviceID := req.MAC
	if managed, lookupErr := managedByMAC(req.MAC); lookupErr == nil && strings.TrimSpace(managed.MAC) != "" {
		monitoringDeviceID = managed.MAC
	}
	if PingV2Global != nil && PingV2Global.Engine != nil {
		monitoringInvalidated = PingV2Global.Engine.InvalidateDevice(monitoringDeviceID)
	}

	if err := removeTrustedDeviceCascade(r.Context(), req.MAC); err != nil {
		if monitoringInvalidated && PingV2Global != nil {
			_, _ = PingV2Global.refreshFromTrusted()
		}
		if errors.Is(err, trusted.ErrDeviceActionInProgress) {
			http.Error(w, err.Error(), http.StatusConflict)
			return
		}
		http.Error(w, "DB error", 500)
		return
	}

	// Reconcile against Managed Inventory after the committed cascade. This also
	// keeps other registrations/metadata authoritative if they changed nearby.
	if PingV2Global != nil {
		_, _ = PingV2Global.refreshFromTrusted()
	}

	w.Write([]byte(`{"ok": true}`))
}

func (s *Server) handleTrustedComment(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(r.Body)

	var req struct {
		MAC     string `json:"mac"`
		Comment string `json:"comment"`
	}

	if err := json.Unmarshal(body, &req); err != nil {
		http.Error(w, "Invalid JSON", 400)
		return
	}

	if req.MAC == "" {
		http.Error(w, "MAC required", 400)
		return
	}

	if err := trusted.UpdateComment(req.MAC, req.Comment); err != nil {
		http.Error(w, "DB error", 500)
		return
	}

	w.Write([]byte(`{"ok": true}`))
}

func (s *Server) handleTrustedAddManual(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(r.Body)

	var dev trusted.DeviceInfo
	if err := json.Unmarshal(body, &dev); err != nil {
		http.Error(w, "Invalid JSON", 400)
		return
	}

	if dev.MAC == "" {
		http.Error(w, "MAC required", 400)
		return
	}

	if !trusted.IsValidMAC(dev.MAC) {
		http.Error(w, "Invalid MAC format", 400)
		return
	}

	if dev.IPv4 == "" {
		http.Error(w, "IP required", 400)
		return
	}

	if !trusted.IsValidIPv4(dev.IPv4) {
		http.Error(w, "Invalid IPv4", 400)
		return
	}

	existsMAC, _ := trusted.IsMACExists(dev.MAC)
	existsIP, _ := trusted.IsIPExists(dev.IPv4)

	if existsMAC && existsIP {
		// ok
	} else if existsMAC && !existsIP {
		// update allowed
	} else if !existsMAC && existsIP {
		http.Error(w, "IP already used by another trusted device", 400)
		return
	}

	now := time.Now().Format("2006-01-02 15:04:05")
	if dev.FirstSeen == "" {
		dev.FirstSeen = now
	}
	dev.LastSeen = now

	if err := trusted.AddOrUpdate(dev); err != nil {
		if errors.Is(err, trusted.ErrLegacyCreateRequiresV2) || errors.Is(err, trusted.ErrManagedMembershipInvariant) {
			http.Error(w, err.Error(), http.StatusConflict)
			return
		}
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}

	w.Write([]byte(`{"ok": true}`))
}

// -------------------- GROUP DELETE --------------------

func (s *Server) handleTrustedGroupDelete(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(r.Body)

	var req struct {
		Name string `json:"name"`
	}

	if err := json.Unmarshal(body, &req); err != nil {
		http.Error(w, "Invalid JSON", 400)
		return
	}

	if req.Name == "" {
		http.Error(w, "Group name required", 400)
		return
	}

	if err := trusted.ClearGroup(req.Name); err != nil {
		http.Error(w, "DB error", 500)
		return
	}

	w.Write([]byte(`{"ok": true}`))
}

// -------------------- GROUP calre --------------------

func handleTrustedUpdateGroup(w http.ResponseWriter, r *http.Request) {
	type Req struct {
		MAC   string `json:"mac"`
		Group string `json:"group"`
	}

	var req Req
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "invalid json", 400)
		return
	}

	if strings.TrimSpace(req.MAC) == "" {
		http.Error(w, "missing mac", 400)
		return
	}

	// تحديث الجروب فقط
	err := trusted.UpdateGroup(req.MAC, req.Group)
	if err != nil {
		http.Error(w, err.Error(), 500)
		return
	}

	w.WriteHeader(200)
	io.WriteString(w, "ok")
}

// -------------------- TRUSTED MEMBERSHIPS (manual multi-group) --------------------

func handleTrustedMembershipsReplace(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")

	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}

	type Req struct {
		MAC      string   `json:"mac"`
		Kind     string   `json:"kind"`
		GroupIDs []string `json:"group_ids"`
	}

	var req Req
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "invalid json", http.StatusBadRequest)
		return
	}

	mac := strings.TrimSpace(req.MAC)
	kind := strings.TrimSpace(req.Kind)
	if mac == "" {
		http.Error(w, "missing mac", http.StatusBadRequest)
		return
	}
	if kind == "" {
		http.Error(w, "missing kind", http.StatusBadRequest)
		return
	}

	// Optional hardening: TRUSTED_V2_ATOMIC=1 performs ping meta sync + membership replace
	// in ONE atomic sqlite transaction by attaching ping.db to the trusted.db connection.
	// Legacy behavior remains the default.
	useAtomic := strings.TrimSpace(os.Getenv("TRUSTED_V2_ATOMIC")) == "1"
	if useAtomic {
		if err := replaceTrustedMembershipsAtomic(r.Context(), mac, req.GroupIDs, kind); err != nil {
			json.NewEncoder(w).Encode(map[string]any{
				"ok":    false,
				"error": err.Error(),
			})
			return
		}
	} else {
		allGroupIDs, err := membershipIDsAfterKindReplacement(mac, kind, req.GroupIDs)
		if err != nil {
			json.NewEncoder(w).Encode(map[string]any{
				"ok":    false,
				"error": err.Error(),
			})
			return
		}
		if err := ApplyTrustedMembershipOrchestration(mac, allGroupIDs); err != nil {
			json.NewEncoder(w).Encode(map[string]any{
				"ok":    false,
				"error": err.Error(),
			})
			return
		}

		if err := trusted.ReplaceMembershipsForKind(mac, kind, req.GroupIDs); err != nil {
			json.NewEncoder(w).Encode(map[string]any{
				"ok":    false,
				"error": err.Error(),
			})
			return
		}
	}

	json.NewEncoder(w).Encode(map[string]any{
		"ok": true,
	})
}

// membershipIDsAfterKindReplacement returns the complete membership view that
// would exist after replacing one kind. Monitoring orchestration needs the
// complete view because the Role membership defines the device ping policy;
// passing only the edited Location/Firmware/Tag IDs can otherwise look like a
// device with no Role assigned.
func membershipIDsAfterKindReplacement(mac, kind string, replacement []string) ([]string, error) {
	_, current, err := trusted.GetByMAC(mac)
	if err != nil {
		return nil, err
	}
	return mergeMembershipIDsForKind(current, kind, replacement), nil
}

// -------------------- PING --------------------

func (s *Server) handlePing(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	ip := net.ParseIP(strings.TrimSpace(r.URL.Query().Get("ip")))
	if ip == nil {
		http.Error(w, "a valid IP address is required", http.StatusBadRequest)
		return
	}

	start := time.Now()
	ctx, cancel := context.WithTimeout(r.Context(), 4*time.Second)
	defer cancel()

	var cmd *exec.Cmd
	if runtime.GOOS == "windows" {
		cmd = exec.CommandContext(ctx, "C:\\Windows\\System32\\ping.exe", "-n", "1", "-w", "2000", ip.String())
	} else {
		cmd = exec.CommandContext(ctx, "ping", "-c", "1", "-W", "2", ip.String())
	}

	out, err := cmd.Output()
	elapsed := time.Since(start).Milliseconds()

	w.Header().Set("Content-Type", "application/json")

	if err != nil {
		json.NewEncoder(w).Encode(map[string]any{
			"ok":    false,
			"error": err.Error(),
		})
		return
	}

	json.NewEncoder(w).Encode(map[string]any{
		"ok":         true,
		"latency_ms": elapsed,
		"output":     string(out),
	})
}

// -------------------- GROUPS API --------------------

func (s *Server) handleGroupsList(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")

	gs, err := groups.List(trusted.DB())
	if err != nil {
		w.WriteHeader(http.StatusInternalServerError)
		_ = json.NewEncoder(w).Encode(map[string]string{
			"error":   "db_error",
			"message": err.Error(),
		})
		return
	}

	_ = json.NewEncoder(w).Encode(gs)
}

func (s *Server) handleGroupsAdd(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(r.Body)

	var g groups.Group
	if err := json.Unmarshal(body, &g); err != nil {
		http.Error(w, "Invalid JSON", 400)
		return
	}

	if g.Name == "" {
		http.Error(w, "Name required", 400)
		return
	}
	g.GroupType = strings.ToLower(strings.TrimSpace(g.GroupType))
	if g.GroupType == "" {
		g.GroupType = "tag"
	}

	switch g.GroupType {
	case "tag", "role", "firmware", "location":
		// ok
	default:
		http.Error(w, "Invalid group_type", 400)
		return
	}
	if g.GroupType == "role" {
		if g.RoleID == nil || strings.TrimSpace(*g.RoleID) == "" {
			http.Error(w, "role_id required for role group", 400)
			return
		}

		// C: validate role_id exists in current ping profile
		if PingDB == nil {
			http.Error(w, "ping_db_not_initialized", 500)
			return
		}
		row := PingDB.SQL.QueryRow(`SELECT profile_json FROM ping_profiles WHERE id='default'`)
		var js string
		if err := row.Scan(&js); err != nil {
			http.Error(w, err.Error(), 500)
			return
		}
		var prof pingx.SmartPingProfile
		if err := json.Unmarshal([]byte(js), &prof); err != nil {
			http.Error(w, "invalid_profile_json", 500)
			return
		}
		if prof.ByRole == nil {
			prof.ByRole = map[pingx.DeviceRole]pingx.RolePingSettings{}
		}
		rk := pingx.DeviceRole(strings.ToLower(strings.TrimSpace(*g.RoleID)))
		if _, ok := prof.ByRole[rk]; !ok {
			http.Error(w, "unknown_role_id", 400)
			return
		}
	} else {
		if g.RoleID != nil && strings.TrimSpace(*g.RoleID) != "" {
			http.Error(w, "role_id not allowed for non-role group", 400)
			return
		}
		g.RoleID = nil
	}
	// ---- policy_id handling ----
	if g.GroupType == "role" {
		if g.PolicyID == nil || strings.TrimSpace(*g.PolicyID) == "" {
			v := strings.TrimSpace(*g.RoleID)
			g.PolicyID = &v
		}
	} else {
		if g.PolicyID != nil && strings.TrimSpace(*g.PolicyID) != "" {
			http.Error(w, "policy_id not allowed for non-role group", 400)
			return
		}
		g.PolicyID = nil
	}

	if err := groups.Add(trusted.DB(), &g); err != nil {
		http.Error(w, err.Error(), 500)
		return
	}

	// Audit (best-effort)
	_ = audit.Emit(trusted.DB(), audit.Event{
		EntityType: "group",
		EntityID:   g.ID,
		Action:     "create",
		Before:     nil,
		After:      g,
		Meta:       map[string]any{"source": "api", "endpoint": "/api/groups/add"},
	})

	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(g)
}

func (s *Server) handleGroupsUpdate(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(r.Body)

	var g groups.Group
	if err := json.Unmarshal(body, &g); err != nil {
		http.Error(w, "Invalid JSON", 400)
		return
	}

	if g.ID == "" {
		http.Error(w, "ID required", 400)
		return
	}
	g.GroupType = strings.ToLower(strings.TrimSpace(g.GroupType))
	if g.GroupType == "" {
		g.GroupType = "tag"
	}

	switch g.GroupType {
	case "tag", "role", "firmware", "location":
		// ok
	default:
		http.Error(w, "Invalid group_type", 400)
		return
	}
	if g.GroupType == "role" {
		if g.RoleID == nil || strings.TrimSpace(*g.RoleID) == "" {
			http.Error(w, "role_id required for role group", 400)
			return
		}

		// C: validate role_id exists in current ping profile
		if PingDB == nil {
			http.Error(w, "ping_db_not_initialized", 500)
			return
		}
		row := PingDB.SQL.QueryRow(`SELECT profile_json FROM ping_profiles WHERE id='default'`)
		var js string
		if err := row.Scan(&js); err != nil {
			http.Error(w, err.Error(), 500)
			return
		}
		var prof pingx.SmartPingProfile
		if err := json.Unmarshal([]byte(js), &prof); err != nil {
			http.Error(w, "invalid_profile_json", 500)
			return
		}
		if prof.ByRole == nil {
			prof.ByRole = map[pingx.DeviceRole]pingx.RolePingSettings{}
		}
		rk := pingx.DeviceRole(strings.ToLower(strings.TrimSpace(*g.RoleID)))
		if _, ok := prof.ByRole[rk]; !ok {
			http.Error(w, "unknown_role_id", 400)
			return
		}
		if g.PolicyID == nil || strings.TrimSpace(*g.PolicyID) == "" {
			v := strings.TrimSpace(*g.RoleID)
			g.PolicyID = &v
		}
	} else {
		if g.RoleID != nil && strings.TrimSpace(*g.RoleID) != "" {
			http.Error(w, "role_id not allowed for non-role group", 400)
			return
		}
		if g.PolicyID != nil && strings.TrimSpace(*g.PolicyID) != "" {
			http.Error(w, "policy_id not allowed for non-role group", 400)
			return
		}
		g.RoleID = nil
		g.PolicyID = nil
	}

	// Snapshot before (best-effort)
	var before any
	if bg, err := groups.GetByID(trusted.DB(), g.ID); err == nil {
		before = bg
	}

	if err := groups.Update(trusted.DB(), &g); err != nil {
		http.Error(w, err.Error(), 500)
		return
	}

	// Snapshot after (best-effort)
	var after any = g
	if ag, err := groups.GetByID(trusted.DB(), g.ID); err == nil {
		after = ag
	}

	_ = audit.Emit(trusted.DB(), audit.Event{
		EntityType: "group",
		EntityID:   g.ID,
		Action:     "update",
		Before:     before,
		After:      after,
		Meta:       map[string]any{"source": "api", "endpoint": "/api/groups/update"},
	})

	w.WriteHeader(204)
}

func (s *Server) handleGroupsDelete(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(r.Body)

	var req struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(body, &req); err != nil {
		http.Error(w, "Invalid JSON", 400)
		return
	}

	if req.ID == "" {
		http.Error(w, "ID required", 400)
		return
	}

	// Snapshot before (best-effort)
	var before any
	if bg, err := groups.GetByID(trusted.DB(), req.ID); err == nil {
		before = bg
	}

	if err := groups.Delete(trusted.DB(), req.ID); err != nil {
		if errors.Is(err, groups.ErrGroupInUse) {
			writeJSON(w, http.StatusConflict, map[string]string{
				"code": "mandatory_group_in_use", "error": "Move assigned devices and remove dependent topology links before deleting this group.",
			})
			return
		}
		http.Error(w, err.Error(), 500)
		return
	}

	_ = audit.Emit(trusted.DB(), audit.Event{
		EntityType: "group",
		EntityID:   req.ID,
		Action:     "delete",
		Before:     before,
		After:      nil,
		Meta:       map[string]any{"source": "api", "endpoint": "/api/groups/delete"},
	})

	w.WriteHeader(204)
}

// --- System Backup & Restore (Always available; no flags) ---

// POST /api/system/backup/create
// Streams a portable backup package (.cxb) as a zip payload containing meta.json and payload/data/*.
func (s *Server) handleSystemBackupCreate(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	// Parse passphrase from multipart form (do NOT put it in URL).
	r.Body = http.MaxBytesReader(w, r.Body, 2<<20) // 2MB cap for form fields
	_ = r.ParseMultipartForm(2 << 20)

	pass := r.FormValue("pass")
	if pass == "" {
		http.Error(w, "missing passphrase", http.StatusBadRequest)
		return
	}

	dbPath := resolvePingDBPath()
	dataDir := filepath.Dir(dbPath)

	ts := time.Now().UTC().Format("20060102-150405")
	filename := "corex-backup-" + ts + ".cxb"

	// Build the complete encrypted package before committing HTTP headers. If a
	// SQLite snapshot or encryption step fails, the client receives an error
	// instead of a truncated file that looks like a successful download.
	tmpOut, err := os.CreateTemp("", "corex-backup-out-*.cxb")
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	tmpName := tmpOut.Name()
	defer os.Remove(tmpName)
	if err := backup.CreateEncryptedBackupToWriter(tmpOut, dataDir, "v2.0.2-r8r2", pass); err != nil {
		_ = tmpOut.Close()
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	if err := tmpOut.Sync(); err != nil {
		_ = tmpOut.Close()
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	st, err := tmpOut.Stat()
	if err != nil {
		_ = tmpOut.Close()
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	if _, err := tmpOut.Seek(0, io.SeekStart); err != nil {
		_ = tmpOut.Close()
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	defer tmpOut.Close()

	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Content-Disposition", "attachment; filename=\""+filename+"\"")
	w.Header().Set("Content-Length", strconv.FormatInt(st.Size(), 10))
	if _, err := io.Copy(w, tmpOut); err != nil {
		log.Println("backup download copy error:", err)
	}
}

// POST /api/system/restore/upload  (multipart form-data: file=<backup.cxb>)
func (s *Server) handleSystemRestoreUpload(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}

	// Hard caps to protect server resources.
	const maxUploadBytes = int64(600 << 20) // 600 MB request cap
	r.Body = http.MaxBytesReader(w, r.Body, maxUploadBytes)

	if err := r.ParseMultipartForm(64 << 20); err != nil { // 64MB memory threshold
		http.Error(w, "invalid multipart form: "+err.Error(), http.StatusBadRequest)
		return
	}

	pass := r.FormValue("pass")
	if pass == "" {
		http.Error(w, "missing passphrase", http.StatusBadRequest)
		return
	}

	file, _, err := r.FormFile("file")
	if err != nil {
		http.Error(w, "missing file: "+err.Error(), http.StatusBadRequest)
		return
	}
	defer file.Close()

	tmp, err := os.CreateTemp("", "corex-upload-*.cxb")
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	defer os.Remove(tmp.Name())
	defer tmp.Close()

	const maxFileBytes = int64(550 << 20) // 550 MB file cap
	n, err := io.Copy(tmp, io.LimitReader(file, maxFileBytes+1))
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	if n > maxFileBytes {
		http.Error(w, "backup file too large", http.StatusRequestEntityTooLarge)
		return
	}

	st, err := tmp.Stat()
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}

	dbPath := resolvePingDBPath()
	dataDir := filepath.Dir(dbPath)

	// V2.0.2-R2 restore safety: decrypt/extract/validate in staging while the live
	// system remains online. Only a fully validated payload may quiesce Core-X.
	stageRoot, err := os.MkdirTemp("", "corex-restore-stage-*")
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	defer os.RemoveAll(stageRoot)
	stageData := filepath.Join(stageRoot, "data")

	head := make([]byte, 4)
	_, _ = tmp.ReadAt(head, 0)
	if string(head) == "CXB1" {
		err = backup.RestoreFromEncryptedReader(tmp, st.Size(), stageData, pass)
	} else {
		err = backup.RestoreFromZipReader(tmp, st.Size(), stageData)
	}
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if err := backup.ValidateDataDir(stageData); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}

	// Enter one coordinated maintenance window only after the uploaded backup
	// has been fully staged and validated. If the restore is rejected before
	// quiesce, the gate is released and normal operation continues. Once live
	// DB handles are closed, maintenance intentionally remains active until the
	// scheduled process restart so no API can touch closed/replaced handles.
	s.controlPlane.beginMaintenance()
	quiesced := false
	defer func() {
		if !quiesced {
			s.controlPlane.endMaintenance()
		}
	}()
	if err := ensureRestoreControlPlaneIdle(); err != nil {
		_ = audit.Emit(trusted.DB(), audit.Event{EntityType: "system_restore", EntityID: "restore", Action: "blocked_active_actions", Meta: map[string]any{"actor": s.actorName(r), "error": err.Error()}})
		http.Error(w, err.Error(), http.StatusConflict)
		return
	}

	quiesceForRestore()
	quiesced = true

	// Swap the already validated staged data into place. RestoreFromDir keeps a
	// previous copy and rolls it back on copy failure.
	if err := withRetry(6, 350*time.Millisecond, func() error {
		return backup.RestoreFromDir(stageData, dataDir)
	}); err != nil {
		// DB handles are closed at this point; force a clean process restart so
		// the rolled-back/original data is reopened instead of leaving Core-X half-alive.
		s.scheduleRestoreRestart(1200 * time.Millisecond)
		http.Error(w, "restore_swap_failed_restart_required: "+err.Error(), http.StatusInternalServerError)
		return
	}

	// Confirm commit before the process exits. The UI verifies the new
	// runtime rather than inferring availability from a countdown.
	const countdownSec = 2
	automatic := s.restoreRestart != nil

	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	_ = json.NewEncoder(w).Encode(map[string]any{
		"ok":             true,
		"phase":          "restored",
		"restart":        automatic,
		"manual_restart": !automatic,
		"started_at":     s.StartedAt.UTC().Format(time.RFC3339Nano),
		"countdown":      countdownSec,
	})

	if f, ok := w.(http.Flusher); ok {
		f.Flush()
	}

	s.scheduleRestoreRestart(countdownSec * time.Second)
}

func (s *Server) scheduleRestoreRestart(delay time.Duration) {
	if s.restoreRestart != nil {
		time.AfterFunc(delay, s.restoreRestart)
	} else {
		time.AfterFunc(delay, func() { os.Exit(75) })
	}
}

func isLoopbackRequest(r *http.Request) bool {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		host = r.RemoteAddr
	}
	ip := net.ParseIP(host)
	if ip == nil {
		return false
	}
	return ip.IsLoopback()
}

func secureCookieForRequest(r *http.Request) bool {
	if r != nil && r.TLS != nil {
		return true
	}
	switch strings.ToLower(strings.TrimSpace(os.Getenv("COREX_COOKIE_SECURE"))) {
	case "1", "true", "yes", "on":
		return true
	default:
		return false
	}
}

func quiesceForRestore() {
	// Cancel and drain Monitoring before closing ping.db. A plain Stop() only
	// signals cancellation and can otherwise race an in-flight probe writer.
	if PingV2Global != nil && PingV2Global.Engine != nil {
		PingV2Global.Engine.StopAndWait()
	}
	// Close PingDB if present.
	if PingDB != nil && PingDB.SQL != nil {
		_ = PingDB.SQL.Close()
	}
	// Close trusted DB if initialized.
	if db := trusted.DB(); db != nil {
		_ = db.Close()
	}

	// Give Windows time to release memory-mapped sections (ping.db-shm / wal).
	time.Sleep(250 * time.Millisecond)
}

func ensureRestoreControlPlaneIdle() error {
	db := trusted.DB()
	if db == nil {
		return errors.New("trusted_db_not_initialized")
	}
	now := time.Now().UTC().Format(time.RFC3339)
	_, _ = db.Exec(`DELETE FROM device_action_reservations WHERE expires_at<=?`, now)

	var reservations, batches, singles int
	if err := db.QueryRow(`SELECT COUNT(*) FROM device_action_reservations WHERE expires_at>?`, now).Scan(&reservations); err != nil {
		return fmt.Errorf("restore_action_check_failed: %w", err)
	}
	if err := db.QueryRow(`SELECT COUNT(*) FROM device_action_batches WHERE state IN ('pending','running','cancel_requested')`).Scan(&batches); err != nil {
		return fmt.Errorf("restore_batch_check_failed: %w", err)
	}
	if err := db.QueryRow(`SELECT COUNT(*) FROM device_action_history WHERE COALESCE(batch_id,'')='' AND status IN ('sending','waiting_down','waiting_up','running')`).Scan(&singles); err != nil {
		return fmt.Errorf("restore_single_check_failed: %w", err)
	}
	maintenanceActive, err := maintenance.CountActive(db)
	if err != nil {
		return fmt.Errorf("restore_maintenance_check_failed: %w", err)
	}
	if maintenanceActive != 0 {
		return errors.New("restore_blocked_active_maintenance_jobs")
	}
	if reservations != 0 || batches != 0 || singles != 0 {
		return fmt.Errorf("restore_blocked_active_device_actions: reservations=%d batches=%d singles=%d", reservations, batches, singles)
	}
	return nil
}

func withRetry(tries int, delay time.Duration, fn func() error) error {
	var last error
	for i := 0; i < tries; i++ {
		if err := fn(); err != nil {
			last = err
			time.Sleep(delay)
			continue
		}
		return nil
	}
	if last == nil {
		last = errors.New("retry failed")
	}
	return last
}

// requireAdminOrLocal protects critical endpoints.
// If auth system is initialized, require admin session.
// Otherwise (before bootstrap), allow only localhost.
func (s *Server) requireAdminOrLocal(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if s.Sessions != nil {
			s.Sessions.RequireAdmin(next)(w, r)
			return
		}
		// fallback: local only
		if !isLoopbackRequest(r) {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		next(w, r)
	}
}

type authLoginReq struct {
	Username string `json:"username"`
	Password string `json:"password"`
}

func (s *Server) handleAuthMe(w http.ResponseWriter, r *http.Request) {
	if s.Sessions == nil {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"ok":            true,
			"bootstrapped":  false,
			"authenticated": false,
		})
		return
	}
	sess, ok := s.Sessions.Get(r)
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"ok":            true,
		"bootstrapped":  s.AuthStore != nil && s.AuthStore.HasAnyUser(),
		"authenticated": ok,
		"username": func() string {
			if ok {
				return sess.Username
			}
			return ""
		}(),
		"role": func() string {
			if ok {
				return sess.Role
			}
			return ""
		}(),
	})
}

func (s *Server) handleAuthLogin(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	if s.AuthStore == nil || s.Sessions == nil {
		http.Error(w, "auth not initialized", http.StatusInternalServerError)
		return
	}
	now := time.Now().UTC()
	if retry := s.loginRetryAfter(r, now); retry > 0 {
		secs := int(retry.Seconds()) + 1
		w.Header().Set("Retry-After", strconv.Itoa(secs))
		http.Error(w, "too many login attempts", http.StatusTooManyRequests)
		return
	}

	var req authLoginReq
	if err := json.NewDecoder(io.LimitReader(r.Body, 16<<10)).Decode(&req); err != nil {
		http.Error(w, "invalid json", http.StatusBadRequest)
		return
	}

	u, err := s.AuthStore.Authenticate(req.Username, req.Password)
	if err != nil {
		s.recordLoginFailure(r, now)
		http.Error(w, "bad credentials", http.StatusUnauthorized)
		return
	}

	s.clearLoginFailures(r)
	_, _ = s.Sessions.CreateSecure(w, u, secureCookieForRequest(r))
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"ok":       true,
		"username": u.Username,
		"role":     u.Role,
	})
}

func (s *Server) handleAuthLogout(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	if s.Sessions != nil {
		s.Sessions.DestroySecure(w, r, secureCookieForRequest(r))
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{"ok": true})
}

func (s *Server) handleAuthBootstrap(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	// Bootstrap must be local-only.
	if !isLoopbackRequest(r) {
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}
	if s.AuthStore == nil || s.Sessions == nil {
		http.Error(w, "auth not initialized", http.StatusInternalServerError)
		return
	}
	if s.AuthStore.HasAnyUser() {
		http.Error(w, "already bootstrapped", http.StatusConflict)
		return
	}
	var req authLoginReq
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "invalid json", http.StatusBadRequest)
		return
	}
	if err := s.AuthStore.BootstrapAdmin(req.Username, req.Password); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	// Auto-login after bootstrap
	u, _ := s.AuthStore.Authenticate(req.Username, req.Password)
	_, _ = s.Sessions.CreateSecure(w, u, secureCookieForRequest(r))
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "username": u.Username, "role": u.Role})
}

func (s *Server) requireAdmin(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if s.Sessions == nil {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		s.Sessions.RequireAdmin(next)(w, r)
	}
}

func (s *Server) handleUsersList(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	if s.AuthStore == nil {
		http.Error(w, "auth not initialized", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(s.AuthStore.ListSafeUsers())
}

type usersCreateReq struct {
	Username string `json:"username"`
	Password string `json:"password"`
	Role     string `json:"role"` // admin|operator|viewer (admin-only create)
}

func (s *Server) handleUsersCreate(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	if s.AuthStore == nil {
		http.Error(w, "auth not initialized", http.StatusInternalServerError)
		return
	}
	var req usersCreateReq
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "invalid json", http.StatusBadRequest)
		return
	}
	role := req.Role
	if strings.TrimSpace(role) == "" {
		role = "operator"
	}
	if err := s.AuthStore.CreateUser(req.Username, req.Password, role); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{"ok": true})
}

type usersSetDisabledReq struct {
	Username string `json:"username"`
	Disabled bool   `json:"disabled"`
}

func (s *Server) handleUsersSetDisabled(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	if s.AuthStore == nil {
		http.Error(w, "auth not initialized", http.StatusInternalServerError)
		return
	}
	var req usersSetDisabledReq
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "invalid json", http.StatusBadRequest)
		return
	}
	if err := s.AuthStore.SetDisabled(req.Username, req.Disabled); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if s.Sessions != nil {
		s.Sessions.InvalidateUser(req.Username)
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{"ok": true})
}

func (s *Server) requireRole(roles []string, next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if s.Sessions == nil {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		s.Sessions.RequireRole(roles, next)(w, r)
	}
}

// requireAuthenticated protects read-only operational endpoints for every signed-in role.
func (s *Server) requireAuthenticated(next http.HandlerFunc) http.HandlerFunc {
	return s.requireRole([]string{"admin", "operator", "viewer"}, next)
}

// requireOperator protects operational mutations. Admins inherit operator capability; viewers are read-only.
func (s *Server) requireOperator(next http.HandlerFunc) http.HandlerFunc {
	return s.requireRole([]string{"admin", "operator"}, next)
}

// requireByMethod applies one role set to safe/read methods and another to mutation methods.
// It is used by legacy mixed GET/POST endpoints without changing their API contract.
func (s *Server) requireByMethod(readRoles, writeRoles []string, next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		roles := writeRoles
		if r.Method == http.MethodGet || r.Method == http.MethodHead {
			roles = readRoles
		}
		s.requireRole(roles, next)(w, r)
	}
}

type usersSetRoleReq struct {
	Username string `json:"username"`
	Role     string `json:"role"`
}

func (s *Server) handleUsersSetRole(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	if s.AuthStore == nil {
		http.Error(w, "auth not initialized", http.StatusInternalServerError)
		return
	}
	var req usersSetRoleReq
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "invalid json", http.StatusBadRequest)
		return
	}
	if err := s.AuthStore.SetRole(req.Username, req.Role); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if s.Sessions != nil {
		s.Sessions.InvalidateUser(req.Username)
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{"ok": true})
}

type authChangePasswordReq struct {
	OldPassword string `json:"old_password"`
	NewPassword string `json:"new_password"`
}

func (s *Server) handleAuthChangePassword(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	if s.Sessions == nil || s.AuthStore == nil {
		http.Error(w, "auth not initialized", http.StatusInternalServerError)
		return
	}

	sess, ok := s.Sessions.Get(r)
	if !ok {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}

	var req authChangePasswordReq
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "invalid json", http.StatusBadRequest)
		return
	}
	if strings.TrimSpace(req.OldPassword) == "" || strings.TrimSpace(req.NewPassword) == "" {
		http.Error(w, "missing fields", http.StatusBadRequest)
		return
	}

	if err := s.AuthStore.ChangePassword(sess.Username, req.OldPassword, req.NewPassword); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}

	s.Sessions.InvalidateUser(sess.Username)

	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "relogin": true})
}
