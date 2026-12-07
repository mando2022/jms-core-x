// Package maintenance owns diagnostic evidence and durable support jobs.
// It never changes inventory identity or invents topology relationships.
package maintenance

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"sort"
	"strings"
	"sync"
	"time"
)

func MAC(v string) string {
	hw, err := net.ParseMAC(strings.TrimSpace(v))
	if err != nil || len(hw) != 6 {
		return ""
	}
	return strings.ToLower(hw.String())
}

func ValidWriteMAC(v string) bool {
	hw, err := net.ParseMAC(v)
	return err == nil && len(hw) == 6 && hw[0]&1 == 0 && hw.String() != "00:00:00:00:00:00"
}

func Hash(v any) string {
	b, _ := json.Marshal(v)
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:])
}

type Observation struct {
	MAC       string `json:"mac"`
	IP        string `json:"ip"`
	SourceIP  string `json:"source_ip"`
	Protocol  string `json:"protocol"`
	Interface string `json:"interface"`
	VLAN      string `json:"vlan"`
	SourceMAC string `json:"source_mac"`
	Chassis   string `json:"chassis"`
	Port      string `json:"port"`
	Name      string `json:"name"`
	Seen      string `json:"seen"`
}

var inbox = struct {
	sync.Mutex
	items   []Observation
	dropped uint64
}{}

// Emit is a bounded memory handoff. Capture never waits on SQLite or performs I/O.
func Emit(o Observation) {
	o.MAC = MAC(o.MAC)
	if o.MAC == "" {
		return
	}
	if o.Seen == "" {
		o.Seen = time.Now().UTC().Format(time.RFC3339Nano)
	}
	o.Protocol = strings.ToUpper(o.Protocol)
	limit := func(v string, n int) string {
		if len(v) > n {
			return v[:n]
		}
		return v
	}
	o.Protocol = limit(o.Protocol, 32)
	o.IP = limit(o.IP, 64)
	o.SourceIP = limit(o.SourceIP, 64)
	o.Interface = limit(o.Interface, 128)
	o.VLAN = limit(o.VLAN, 64)
	o.Chassis = limit(o.Chassis, 256)
	o.Port = limit(o.Port, 256)
	o.Name = limit(o.Name, 256)
	o.SourceMAC = limit(o.SourceMAC, 32)
	inbox.Lock()
	defer inbox.Unlock()
	if len(inbox.items) >= 2048 {
		inbox.dropped++
		return
	}
	inbox.items = append(inbox.items, o)
}

func Dropped() uint64 { inbox.Lock(); defer inbox.Unlock(); return inbox.dropped }

func Init(db *sql.DB) error {
	if db == nil {
		return errors.New("trusted DB unavailable")
	}
	_, err := db.Exec(`
CREATE TABLE IF NOT EXISTS maintenance_observations(id TEXT PRIMARY KEY,mac TEXT NOT NULL,ip TEXT NOT NULL,protocol TEXT NOT NULL,interface TEXT NOT NULL,chassis TEXT NOT NULL,payload TEXT NOT NULL,last_seen TEXT NOT NULL);
CREATE INDEX IF NOT EXISTS maintenance_observations_seen ON maintenance_observations(last_seen);
CREATE TABLE IF NOT EXISTS maintenance_cases(id TEXT PRIMARY KEY,kind TEXT NOT NULL,mac TEXT NOT NULL,name TEXT NOT NULL,ip TEXT NOT NULL,observed_mac TEXT NOT NULL,state TEXT NOT NULL,reviewed INTEGER NOT NULL DEFAULT 0,detail TEXT NOT NULL,first_seen TEXT NOT NULL,last_seen TEXT NOT NULL);
CREATE INDEX IF NOT EXISTS maintenance_cases_state ON maintenance_cases(state,last_seen);
CREATE TABLE IF NOT EXISTS maintenance_jobs(id TEXT PRIMARY KEY,request_key TEXT NOT NULL UNIQUE,actor TEXT NOT NULL,operation TEXT NOT NULL,mac TEXT NOT NULL,name TEXT NOT NULL,ip TEXT NOT NULL,state TEXT NOT NULL,detail TEXT NOT NULL DEFAULT '',evidence TEXT NOT NULL DEFAULT '{}',snapshot_hash TEXT NOT NULL,created_at TEXT NOT NULL,completed_at TEXT NOT NULL DEFAULT '');
CREATE INDEX IF NOT EXISTS maintenance_jobs_mac ON maintenance_jobs(mac,state);
CREATE TRIGGER IF NOT EXISTS maintenance_block_identity_update BEFORE UPDATE OF mac,ipv4 ON trusted_devices
WHEN (lower(OLD.mac)<>lower(NEW.mac) OR OLD.ipv4<>NEW.ipv4) AND EXISTS(SELECT 1 FROM maintenance_jobs j WHERE j.mac=lower(replace(OLD.mac,'-',':')) AND j.state IN ('queued','running','writing'))
BEGIN SELECT RAISE(ABORT,'maintenance_device_busy'); END;
CREATE TRIGGER IF NOT EXISTS maintenance_block_device_delete BEFORE DELETE ON trusted_devices
WHEN EXISTS(SELECT 1 FROM maintenance_jobs j WHERE j.mac=lower(replace(OLD.mac,'-',':')) AND j.state IN ('queued','running','writing'))
BEGIN SELECT RAISE(ABORT,'maintenance_device_busy'); END;
CREATE TRIGGER IF NOT EXISTS maintenance_block_membership_delete BEFORE DELETE ON device_group_memberships
WHEN EXISTS(SELECT 1 FROM maintenance_jobs j WHERE j.mac=lower(replace(OLD.mac,'-',':')) AND j.state IN ('queued','running','writing'))
BEGIN SELECT RAISE(ABORT,'maintenance_device_busy'); END;
CREATE TRIGGER IF NOT EXISTS maintenance_block_membership_insert BEFORE INSERT ON device_group_memberships
WHEN EXISTS(SELECT 1 FROM maintenance_jobs j WHERE j.mac=lower(replace(NEW.mac,'-',':')) AND j.state IN ('queued','running','writing'))
BEGIN SELECT RAISE(ABORT,'maintenance_device_busy'); END;
CREATE TRIGGER IF NOT EXISTS maintenance_block_membership_update BEFORE UPDATE OF mac,kind,group_id ON device_group_memberships
WHEN EXISTS(SELECT 1 FROM maintenance_jobs j WHERE j.mac IN (lower(replace(NEW.mac,'-',':')),lower(replace(OLD.mac,'-',':'))) AND j.state IN ('queued','running','writing'))
BEGIN SELECT RAISE(ABORT,'maintenance_device_busy'); END;
CREATE TRIGGER IF NOT EXISTS maintenance_block_pin_delete BEFORE DELETE ON device_action_ssh_host_keys
WHEN EXISTS(SELECT 1 FROM maintenance_jobs j WHERE j.mac=lower(replace(OLD.mac,'-',':')) AND j.state IN ('queued','running','writing'))
BEGIN SELECT RAISE(ABORT,'maintenance_device_busy'); END;
CREATE TRIGGER IF NOT EXISTS maintenance_block_pin_update BEFORE UPDATE OF mac,host_key_sha256 ON device_action_ssh_host_keys
WHEN EXISTS(SELECT 1 FROM maintenance_jobs j WHERE j.mac=lower(replace(OLD.mac,'-',':')) AND j.state IN ('queued','running','writing'))
BEGIN SELECT RAISE(ABORT,'maintenance_device_busy'); END;
`)
	return err
}

// Recover never replays a write. Stored diagnostics and history survive restart.
func Recover(db *sql.DB) error {
	if _, err := db.Exec(`UPDATE maintenance_jobs SET state=CASE WHEN state='writing' THEN 'unknown_result' ELSE 'interrupted' END,detail='Core-X restarted; no command was replayed',completed_at=? WHERE state IN ('queued','running','writing')`, time.Now().UTC().Format(time.RFC3339Nano)); err != nil {
		return err
	}
	_, err := db.Exec(`DELETE FROM device_action_reservations WHERE owner_type='maintenance'`)
	return err
}

type Case struct {
	ID          string `json:"id"`
	Kind        string `json:"kind"`
	MAC         string `json:"mac"`
	Name        string `json:"name"`
	IP          string `json:"ip"`
	ObservedMAC string `json:"observed_mac"`
	State       string `json:"state"`
	Reviewed    bool   `json:"reviewed"`
	Detail      string `json:"detail"`
	FirstSeen   string `json:"first_seen"`
	LastSeen    string `json:"last_seen"`
}

func Cases(db *sql.DB) ([]Case, error) {
	rows, err := db.Query(`SELECT id,kind,mac,name,ip,observed_mac,state,reviewed,detail,first_seen,last_seen FROM maintenance_cases ORDER BY state='active' DESC,last_seen DESC LIMIT 250`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Case{}
	for rows.Next() {
		var c Case
		if err := rows.Scan(&c.ID, &c.Kind, &c.MAC, &c.Name, &c.IP, &c.ObservedMAC, &c.State, &c.Reviewed, &c.Detail, &c.FirstSeen, &c.LastSeen); err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

// Flush persists distinct observations before deriving cases. Resolution means
// evidence aged out, not that a hardware fault was proved repaired.
func Flush(db *sql.DB) error {
	inbox.Lock()
	batch := inbox.items
	inbox.items = nil
	inbox.Unlock()
	tx, err := db.Begin()
	if err != nil {
		requeue(batch)
		return err
	}
	defer tx.Rollback()
	for _, o := range batch {
		key := o
		key.Seen = ""
		raw, _ := json.Marshal(o)
		if _, err = tx.Exec(`INSERT INTO maintenance_observations(id,mac,ip,protocol,interface,chassis,payload,last_seen) VALUES(?,?,?,?,?,?,?,?) ON CONFLICT(id) DO UPDATE SET payload=excluded.payload,last_seen=excluded.last_seen`, Hash(key), o.MAC, o.IP, o.Protocol, o.Interface, o.Chassis, string(raw), o.Seen); err != nil {
			requeue(batch)
			return err
		}
	}
	if _, err = tx.Exec(`DELETE FROM maintenance_observations WHERE last_seen<?`, time.Now().Add(-7*24*time.Hour).UTC().Format(time.RFC3339Nano)); err != nil {
		requeue(batch)
		return err
	}
	if _, err = tx.Exec(`DELETE FROM maintenance_observations WHERE id IN (SELECT id FROM maintenance_observations ORDER BY last_seen DESC LIMIT -1 OFFSET 5000)`); err != nil {
		requeue(batch)
		return err
	}
	if err = tx.Commit(); err != nil {
		requeue(batch)
		return err
	}
	return Detect(db)
}

func requeue(batch []Observation) {
	for _, o := range batch {
		Emit(o)
	}
}

func Detect(db *sql.DB) error {
	rows, err := db.Query(`SELECT payload FROM maintenance_observations WHERE last_seen>=? ORDER BY last_seen`, time.Now().Add(-5*time.Minute).UTC().Format(time.RFC3339Nano))
	if err != nil {
		return err
	}
	observations := []Observation{}
	for rows.Next() {
		var raw string
		if err = rows.Scan(&raw); err != nil {
			rows.Close()
			return err
		}
		var o Observation
		if json.Unmarshal([]byte(raw), &o) == nil {
			observations = append(observations, o)
		}
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return err
	}
	rows, err = db.Query(`SELECT mac,ipv4,name FROM trusted_devices`)
	if err != nil {
		return err
	}
	type device struct{ mac, ip, name string }
	devices := []device{}
	for rows.Next() {
		var d device
		if err = rows.Scan(&d.mac, &d.ip, &d.name); err != nil {
			rows.Close()
			return err
		}
		d.mac = MAC(d.mac)
		devices = append(devices, d)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return err
	}
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err = tx.Exec(`UPDATE maintenance_cases SET state='resolved' WHERE state='active'`); err != nil {
		return err
	}
	put := func(kind string, d device, observed, detail, seen string) error {
		id := Hash([]string{kind, d.mac, observed})
		_, e := tx.Exec(`INSERT INTO maintenance_cases(id,kind,mac,name,ip,observed_mac,state,detail,first_seen,last_seen) VALUES(?,?,?,?,?,?,'active',?,?,?) ON CONFLICT(id) DO UPDATE SET state='active',name=excluded.name,ip=excluded.ip,detail=excluded.detail,last_seen=excluded.last_seen`, id, kind, d.mac, d.name, d.ip, observed, detail, seen, seen)
		return e
	}
	for _, d := range devices {
		for _, o := range observations {
			if d.ip != "" && o.IP == d.ip && o.MAC != d.mac {
				if err = put("identity_candidate", d, o.MAC, "Different MAC observed at the Managed IP. Address match is not proof of identity; review SSH identity before any repair.", o.Seen); err != nil {
					return err
				}
			}
		}
		ipsByDomain := map[string]map[string]bool{}
		ipSeen := ""
		for _, o := range observations {
			at, e := time.Parse(time.RFC3339Nano, o.Seen)
			age := time.Since(at)
			ip := net.ParseIP(o.IP)
			if o.MAC != d.mac || e != nil || age < 0 || age > 30*time.Second || ip == nil || ip.To4() == nil || ip.IsUnspecified() || ip.IsLoopback() {
				continue
			}
			domain := o.Protocol + "|" + o.Interface + "|" + o.VLAN
			if ipsByDomain[domain] == nil {
				ipsByDomain[domain] = map[string]bool{}
			}
			ipsByDomain[domain][ip.String()] = true
			if o.Seen > ipSeen {
				ipSeen = o.Seen
			}
		}
		for _, ips := range ipsByDomain {
			if len(ips) > 1 {
				values := []string{}
				for ip := range ips {
					values = append(values, ip)
				}
				sort.Strings(values)
				if err = put("duplicate_ip_candidate", d, d.mac, "Same MAC observed at multiple IPs within 30 seconds in one capture domain: "+strings.Join(values, ", ")+". Multiple IPs can belong to one device; the user must confirm a physical duplicate before manual replacement.", ipSeen); err != nil {
					return err
				}
				break
			}
		}
		byDomain := map[string]map[string]bool{}
		latestSeen := ""
		for _, o := range observations {
			if o.MAC != d.mac || o.Chassis == "" {
				continue
			}
			at, e := time.Parse(time.RFC3339Nano, o.Seen)
			if e != nil || time.Since(at) > 30*time.Second {
				continue
			}
			domain := o.Protocol + "|" + o.Interface + "|" + o.VLAN
			if byDomain[domain] == nil {
				byDomain[domain] = map[string]bool{}
			}
			byDomain[domain][o.Chassis] = true
			if o.Seen > latestSeen {
				latestSeen = o.Seen
			}
		}
		for _, chs := range byDomain {
			if len(chs) > 1 {
				if err = put("duplicate_candidate", d, d.mac, "Conflicting chassis identifiers observed within 30 seconds in one capture domain. This is a candidate, not a confirmed duplicate device.", latestSeen); err != nil {
					return err
				}
				break
			}
		}
	}
	return tx.Commit()
}

type Job struct {
	RequestedMAC  string          `json:"-"`
	RequestHash   string          `json:"-"`
	ID            string          `json:"id"`
	Actor         string          `json:"actor"`
	Operation     string          `json:"operation"`
	MAC           string          `json:"mac"`
	Name          string          `json:"name"`
	IP            string          `json:"ip"`
	State         string          `json:"state"`
	Detail        string          `json:"detail"`
	Evidence      json.RawMessage `json:"evidence"`
	SnapshotHash  string          `json:"snapshot_hash"`
	CreatedAt     string          `json:"created_at"`
	CompletedAt   string          `json:"completed_at"`
	InventoryHash string          `json:"-"`
}

func Jobs(db *sql.DB) ([]Job, error) {
	rows, err := db.Query(`SELECT id,actor,operation,mac,name,ip,state,detail,evidence,snapshot_hash,created_at,completed_at FROM maintenance_jobs ORDER BY created_at DESC LIMIT 200`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Job{}
	for rows.Next() {
		var j Job
		var raw string
		if err = rows.Scan(&j.ID, &j.Actor, &j.Operation, &j.MAC, &j.Name, &j.IP, &j.State, &j.Detail, &raw, &j.SnapshotHash, &j.CreatedAt, &j.CompletedAt); err != nil {
			return nil, err
		}
		j.Evidence = json.RawMessage(raw)
		out = append(out, j)
	}
	return out, rows.Err()
}

type inventoryQuery interface {
	Query(string, ...any) (*sql.Rows, error)
	QueryRow(string, ...any) *sql.Row
}

// Read job status without traversing inventory or topology.
func ReadJob(ctx context.Context, db *sql.DB, id string) (Job, error) {
	var j Job
	var raw string
	err := db.QueryRowContext(ctx, `SELECT id,actor,operation,mac,name,ip,state,detail,evidence,snapshot_hash,created_at,completed_at FROM maintenance_jobs WHERE id=?`, id).Scan(&j.ID, &j.Actor, &j.Operation, &j.MAC, &j.Name, &j.IP, &j.State, &j.Detail, &raw, &j.SnapshotHash, &j.CreatedAt, &j.CompletedAt)
	j.Evidence = json.RawMessage(raw)
	return j, err
}

// InventoryHash can be computed again inside the admission transaction, so a
// membership/IP/pin edit between HTTP validation and job insertion is rejected.
func InventoryHash(q inventoryQuery, mac string) (string, error) {
	var ip, name, first, pin string
	if err := q.QueryRow(`SELECT COALESCE(ipv4,''),COALESCE(name,''),COALESCE(first_seen,'') FROM trusted_devices WHERE lower(replace(mac,'-',':'))=?`, mac).Scan(&ip, &name, &first); err != nil {
		return "", err
	}
	if err := q.QueryRow(`SELECT host_key_sha256 FROM device_action_ssh_host_keys WHERE lower(replace(mac,'-',':'))=?`, mac).Scan(&pin); err != nil && !errors.Is(err, sql.ErrNoRows) {
		return "", err
	}
	rows, err := q.Query(`SELECT kind,group_id FROM device_group_memberships WHERE lower(replace(mac,'-',':'))=? ORDER BY kind,group_id`, mac)
	if err != nil {
		return "", err
	}
	parts := []string{mac, ip, name, first, pin}
	for rows.Next() {
		var kind, id string
		if err = rows.Scan(&kind, &id); err != nil {
			rows.Close()
			return "", err
		}
		parts = append(parts, kind, id)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return "", err
	}
	return Hash(parts), nil
}

// Admit atomically checks identity, idempotency and the shared device reservation.
func Admit(db *sql.DB, j Job, requestKey string) (string, bool, error) {
	if requestKey == "" || len(requestKey) > 120 {
		return "", false, errors.New("invalid request key")
	}
	tx, err := db.Begin()
	if err != nil {
		return "", false, err
	}
	defer tx.Rollback()
	var existing, actor, operation, mac, hash, raw string
	err = tx.QueryRow(`SELECT id,actor,operation,mac,snapshot_hash,evidence FROM maintenance_jobs WHERE request_key=?`, requestKey).Scan(&existing, &actor, &operation, &mac, &hash, &raw)
	if err == nil {
		var input struct {
			RequestHash string `json:"request_payload_hash"`
		}
		_ = json.Unmarshal([]byte(raw), &input)
		if actor != j.Actor || operation != j.Operation || mac != j.MAC || hash != j.SnapshotHash || input.RequestHash != j.RequestHash {
			return "", false, errors.New("request key already used")
		}
		return existing, false, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return "", false, err
	}
	var ip, name string
	if err = tx.QueryRow(`SELECT ipv4,name FROM trusted_devices WHERE lower(replace(mac,'-',':'))=?`, j.MAC).Scan(&ip, &name); err != nil {
		return "", false, err
	}
	if ip != j.IP || name != j.Name {
		return "", false, errors.New("inventory_changed")
	}
	actual, err := InventoryHash(tx, j.MAC)
	if err != nil {
		return "", false, err
	}
	if actual != j.InventoryHash {
		return "", false, errors.New("inventory_changed")
	}
	var active int
	if err = tx.QueryRow(`SELECT COUNT(*) FROM maintenance_jobs WHERE mac=? AND state IN ('queued','running','writing')`, j.MAC).Scan(&active); err != nil {
		return "", false, err
	}
	if active > 0 {
		return "", false, errors.New("maintenance_device_busy")
	}
	if ManualMACOperation(j.Operation) {
		if err = CheckReplacementConflicts(tx, j.Operation, j.RequestedMAC, j.MAC, j.IP, j.ID); err != nil {
			return "", false, err
		}
	}
	var expiry string
	err = tx.QueryRow(`SELECT expires_at FROM device_action_reservations WHERE mac=?`, j.MAC).Scan(&expiry)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return "", false, err
	}
	if expiry != "" && expiry > time.Now().UTC().Format(time.RFC3339) {
		return "", false, errors.New("device_action_in_progress")
	}
	rawInput, _ := json.Marshal(map[string]string{"requested_mac": j.RequestedMAC, "request_payload_hash": j.RequestHash})
	if _, err = tx.Exec(`INSERT INTO maintenance_jobs(id,request_key,actor,operation,mac,name,ip,state,snapshot_hash,created_at,evidence) VALUES(?,?,?,?,?,?,?,'queued',?,?,?)`, j.ID, requestKey, j.Actor, j.Operation, j.MAC, j.Name, j.IP, j.SnapshotHash, j.CreatedAt, string(rawInput)); err != nil {
		return "", false, err
	}
	if _, err = tx.Exec(`INSERT INTO device_action_reservations(mac,action,owner_type,owner_id,reserved_at,expires_at) VALUES(?,'maintenance','maintenance',?,?,?) ON CONFLICT(mac) DO UPDATE SET action=excluded.action,owner_type=excluded.owner_type,owner_id=excluded.owner_id,reserved_at=excluded.reserved_at,expires_at=excluded.expires_at`, j.MAC, j.ID, time.Now().UTC().Format(time.RFC3339), time.Now().Add(10*time.Minute).UTC().Format(time.RFC3339)); err != nil {
		return "", false, err
	}

	if ManualMACOperation(j.Operation) {
		addresses, e := ReplacementAddresses(j.Operation, j.RequestedMAC)
		if e != nil {
			return "", false, e
		}
		for _, address := range addresses {
			if address == j.MAC {
				continue
			}
			if _, err = tx.Exec(`INSERT INTO device_action_reservations(mac,action,owner_type,owner_id,reserved_at,expires_at) VALUES(?,'maintenance','maintenance',?,?,?) ON CONFLICT(mac) DO UPDATE SET action=excluded.action,owner_type=excluded.owner_type,owner_id=excluded.owner_id,reserved_at=excluded.reserved_at,expires_at=excluded.expires_at`, address, j.ID, time.Now().UTC().Format(time.RFC3339), time.Now().Add(10*time.Minute).UTC().Format(time.RFC3339)); err != nil {
				return "", false, err
			}
		}
	}
	if err = tx.Commit(); err != nil {
		return "", false, err
	}
	return j.ID, true, nil
}

func Finish(db *sql.DB, id, state, detail string, evidence any) error {
	raw, err := json.Marshal(evidence)
	if err != nil {
		return err
	}
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err = tx.Exec(`UPDATE maintenance_jobs SET state=?,detail=?,evidence=?,completed_at=? WHERE id=? AND state IN ('queued','running','writing')`, state, detail, string(raw), time.Now().UTC().Format(time.RFC3339Nano), id); err != nil {
		return err
	}
	if _, err = tx.Exec(`DELETE FROM device_action_reservations WHERE owner_type='maintenance' AND owner_id=?`, id); err != nil {
		return err
	}
	return tx.Commit()
}

func CountActive(db *sql.DB) (int, error) {
	var n int
	err := db.QueryRow(`SELECT COUNT(*) FROM maintenance_jobs WHERE state IN ('queued','running','writing')`).Scan(&n)
	return n, err
}

func SetState(db *sql.DB, id, state string) error {
	if state != "running" && state != "writing" {
		return fmt.Errorf("invalid job transition")
	}
	result, err := db.Exec(`UPDATE maintenance_jobs SET state=? WHERE id=? AND state IN ('queued','running')`, state, id)
	if err != nil {
		return err
	}
	count, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if count != 1 {
		return errors.New("maintenance job is missing or no longer active")
	}
	return nil
}

// Progress never changes a job's lifecycle or revives a terminal result.
func SetProgress(db *sql.DB, id, detail string) error {
	_, err := db.Exec(`UPDATE maintenance_jobs SET detail=? WHERE id=? AND state IN ('queued','running','writing')`, detail, id)
	return err
}

// Identity observations are scoped to the Managed MAC and recorded only by a
// successful explicit SSH verification. Legacy jobs provide no Wi-Fi baseline.
func WiFiBaseline(db *sql.DB, mac string) ([]string, error) {
	rows, err := db.Query(`SELECT evidence FROM maintenance_jobs WHERE mac=? AND operation='verify' AND state='succeeded' ORDER BY completed_at DESC LIMIT 200`, MAC(mac))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var raw string
		if err := rows.Scan(&raw); err != nil {
			return nil, err
		}
		var evidence struct {
			Probe Probe `json:"probe"`
		}
		if json.Unmarshal([]byte(raw), &evidence) == nil && SameWiFiIdentity(evidence.Probe.WiFiMACs, evidence.Probe.WiFiMACs) {
			return evidence.Probe.WiFiMACs, nil
		}
	}
	return nil, rows.Err()
}
