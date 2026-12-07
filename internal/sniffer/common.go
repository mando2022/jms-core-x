package sniffer

import (
	"net"
	"sort"
	"strings"
	"sync"
	"time"

	"discoverypro/internal/maintenance"
	"discoverypro/internal/model"
)

// Keep the V1.3 freshness window unchanged. V1.4 changes the ownership of
// freshness: each protocol observation expires independently instead of one
// device-wide LastSeen being refreshed by any protocol.
const announcementDefaultTTL = 5 * time.Minute

var protocolPriority = map[string]int{
	"UBNT": 90,
	"MNDP": 80,
	"LLDP": 70,
	"CDP":  60,
	"SSDP": 40,
}

// Per-protocol TTLs are intentionally initialized to the existing V1.3 five
// minute window. Keeping the durations unchanged avoids silently changing
// discovery sensitivity while still fixing stale cross-protocol state. The map
// makes future tuning explicit and protocol-local.
var announcementTTLByProtocol = map[string]time.Duration{
	"UBNT": announcementDefaultTTL,
	"MNDP": announcementDefaultTTL,
	"LLDP": announcementDefaultTTL,
	"CDP":  announcementDefaultTTL,
	"SSDP": announcementDefaultTTL,
}

type protocolObservation struct {
	Device   model.Device
	LastSeen time.Time
}

type announcementEntry struct {
	// One observation per protocol is retained for this identity. Effective
	// device fields are recomputed from fresh observations on every snapshot;
	// stale protocol data therefore cannot be kept alive by another protocol.
	Observations map[string]*protocolObservation
}

type announcementStore struct {
	mu      sync.Mutex
	devices map[string]*announcementEntry

	// now is injectable for deterministic freshness tests. Production leaves it
	// nil and uses time.Now.
	now func() time.Time
}

var announced = &announcementStore{devices: make(map[string]*announcementEntry)}

func (s *announcementStore) currentTime() time.Time {
	if s != nil && s.now != nil {
		return s.now()
	}
	return time.Now()
}

func protocolTTL(protocol string) time.Duration {
	protocol = strings.ToUpper(strings.TrimSpace(protocol))
	if ttl, ok := announcementTTLByProtocol[protocol]; ok && ttl > 0 {
		return ttl
	}
	return announcementDefaultTTL
}

func normalizeMAC(v string) string {
	v = strings.ToUpper(strings.TrimSpace(strings.ReplaceAll(v, "-", ":")))
	if hw, err := net.ParseMAC(v); err == nil && len(hw) == 6 {
		m := strings.ToUpper(hw.String())
		if m != "00:00:00:00:00:00" && m != "FF:FF:FF:FF:FF:FF" {
			return m
		}
	}
	return ""
}

func validIPv4(v string) bool {
	ip := net.ParseIP(strings.TrimSpace(v))
	return ip != nil && ip.To4() != nil && !strings.HasPrefix(strings.TrimSpace(v), "0.")
}

func cleanText(v []byte) string {
	return strings.Trim(string(v), "\x00 \t\r\n")
}

func appendProtocol(list []string, p string) []string {
	for _, x := range list {
		if x == p {
			return list
		}
	}
	return append(list, p)
}

func setObservationString(incoming string, target *string) {
	incoming = strings.TrimSpace(incoming)
	if incoming == "" || strings.EqualFold(incoming, "unknown") {
		return
	}
	*target = incoming
}

func mergeProtocolObservation(protocol string, current, incoming model.Device) model.Device {
	// Preserve useful fields when a protocol emits a partial update, but never
	// mix data from different protocols here. Cross-protocol precedence is
	// applied later while building the effective snapshot.
	setObservationString(incoming.MAC, &current.MAC)
	setObservationString(incoming.IPv4, &current.IPv4)
	setObservationString(incoming.IPv6, &current.IPv6)
	setObservationString(incoming.Hostname, &current.Hostname)
	setObservationString(incoming.Desc, &current.Desc)
	setObservationString(incoming.Port, &current.Port)
	setObservationString(incoming.Type, &current.Type)
	setObservationString(incoming.Vendor, &current.Vendor)
	setObservationString(incoming.Model, &current.Model)
	setObservationString(incoming.Platform, &current.Platform)
	setObservationString(incoming.Version, &current.Version)
	setObservationString(incoming.Firmware, &current.Firmware)
	setObservationString(incoming.SSID, &current.SSID)
	setObservationString(incoming.Capabilities, &current.Capabilities)
	setObservationString(incoming.ChassisID, &current.ChassisID)
	setObservationString(incoming.SourceIP, &current.SourceIP)
	setObservationString(incoming.Iface, &current.Iface)

	if current.Extra == nil {
		current.Extra = map[string]any{}
	}
	for k, v := range incoming.Extra {
		if v != nil {
			current.Extra[k] = v
		}
	}

	// Preserve JMS behaviour: only an explicit fresh UBNT NORMAL/LOOP report
	// changes the AP-reported state. An unrelated/partial UBNT packet must not
	// erase it. If UBNT itself expires, snapshot recomputation removes the state.
	if strings.EqualFold(protocol, "UBNT") {
		status := strings.ToUpper(strings.TrimSpace(incoming.LoopStatus))
		if status == "NORMAL" || status == "LOOP" {
			current.LoopStatus = status
			current.LoopDetail = strings.TrimSpace(incoming.LoopDetail)
			if status == "NORMAL" {
				current.LoopDetail = ""
			}
		}
	} else {
		current.LoopStatus = ""
		current.LoopDetail = ""
	}

	// Protocol membership and effective LastSeen are generated by snapshot().
	current.Protocols = nil
	current.LastSeen = ""
	return current
}

func (s *announcementStore) upsert(protocol string, d model.Device) {
	protocol = strings.ToUpper(strings.TrimSpace(protocol))
	if protocol == "" {
		return
	}
	if d.MAC != "" {
		d.MAC = normalizeMAC(d.MAC)
	}
	key := ""
	if d.MAC != "" {
		key = "mac:" + d.MAC
	} else if validIPv4(d.IPv4) {
		// Intentionally protocol-scoped: never fuse two MAC-less observations by IP.
		// This avoids turning an IP reuse/conflict into a false device identity.
		key = strings.ToLower(protocol) + ":ip:" + d.IPv4
	} else if d.ChassisID != "" {
		key = strings.ToLower(protocol) + ":chassis:" + strings.ToUpper(d.ChassisID)
	} else {
		return
	}

	now := s.currentTime()
	if s == announced {
		str := func(key string) string { v, _ := d.Extra[key].(string); return v }
		maintenance.Emit(maintenance.Observation{MAC: d.MAC, IP: d.IPv4, SourceIP: d.SourceIP, Protocol: protocol, Interface: d.Iface, Chassis: d.ChassisID, Port: d.Port, Name: d.Hostname, SourceMAC: str("source_mac"), VLAN: str("capture_vlan"), Seen: now.UTC().Format(time.RFC3339Nano)})
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	entry, ok := s.devices[key]
	if !ok {
		entry = &announcementEntry{Observations: make(map[string]*protocolObservation)}
		s.devices[key] = entry
	}
	if entry.Observations == nil {
		entry.Observations = make(map[string]*protocolObservation)
	}
	obs, ok := entry.Observations[protocol]
	if !ok {
		obs = &protocolObservation{Device: model.Device{Extra: map[string]any{}}}
		entry.Observations[protocol] = obs
	}
	obs.Device = mergeProtocolObservation(protocol, obs.Device, d)
	obs.LastSeen = now
}

func mergeEffectiveField(priority int, name, incoming string, target *string, fieldPriority map[string]int) {
	incoming = strings.TrimSpace(incoming)
	if incoming == "" || strings.EqualFold(incoming, "unknown") {
		return
	}
	if strings.TrimSpace(*target) == "" || priority >= fieldPriority[name] {
		*target = incoming
		fieldPriority[name] = priority
	}
}

func buildEffectiveDevice(observations map[string]*protocolObservation) (model.Device, time.Time, string) {
	effective := model.Device{Extra: map[string]any{}}
	fieldPriority := make(map[string]int)
	var newest time.Time
	newestProtocol := ""

	// Extra values are merged low -> high priority, so higher-authority
	// protocols win deterministically instead of depending on map iteration.
	protocols := make([]string, 0, len(observations))
	for protocol := range observations {
		protocols = append(protocols, protocol)
	}
	sort.Slice(protocols, func(i, j int) bool {
		pi, pj := protocolPriority[protocols[i]], protocolPriority[protocols[j]]
		if pi == pj {
			return protocols[i] < protocols[j]
		}
		return pi < pj
	})
	for _, protocol := range protocols {
		obs := observations[protocol]
		if obs == nil {
			continue
		}
		for k, v := range obs.Device.Extra {
			if v != nil {
				effective.Extra[k] = v
			}
		}
	}

	for _, protocol := range protocols {
		obs := observations[protocol]
		if obs == nil {
			continue
		}
		priority := protocolPriority[protocol]
		if priority == 0 {
			priority = 10
		}
		d := obs.Device
		mergeEffectiveField(priority, "mac", d.MAC, &effective.MAC, fieldPriority)
		mergeEffectiveField(priority, "ipv4", d.IPv4, &effective.IPv4, fieldPriority)
		mergeEffectiveField(priority, "ipv6", d.IPv6, &effective.IPv6, fieldPriority)
		mergeEffectiveField(priority, "hostname", d.Hostname, &effective.Hostname, fieldPriority)
		mergeEffectiveField(priority, "desc", d.Desc, &effective.Desc, fieldPriority)
		mergeEffectiveField(priority, "port", d.Port, &effective.Port, fieldPriority)
		mergeEffectiveField(priority, "type", d.Type, &effective.Type, fieldPriority)
		mergeEffectiveField(priority, "vendor", d.Vendor, &effective.Vendor, fieldPriority)
		mergeEffectiveField(priority, "model", d.Model, &effective.Model, fieldPriority)
		mergeEffectiveField(priority, "platform", d.Platform, &effective.Platform, fieldPriority)
		mergeEffectiveField(priority, "version", d.Version, &effective.Version, fieldPriority)
		mergeEffectiveField(priority, "firmware", d.Firmware, &effective.Firmware, fieldPriority)
		mergeEffectiveField(priority, "ssid", d.SSID, &effective.SSID, fieldPriority)
		mergeEffectiveField(priority, "capabilities", d.Capabilities, &effective.Capabilities, fieldPriority)
		mergeEffectiveField(priority, "chassis_id", d.ChassisID, &effective.ChassisID, fieldPriority)
		mergeEffectiveField(priority, "source_ip", d.SourceIP, &effective.SourceIP, fieldPriority)
		mergeEffectiveField(priority, "iface", d.Iface, &effective.Iface, fieldPriority)

		// LOOP/NORMAL is valid only while the UBNT observation itself is fresh.
		if protocol == "UBNT" && (d.LoopStatus == "NORMAL" || d.LoopStatus == "LOOP") {
			effective.LoopStatus = d.LoopStatus
			effective.LoopDetail = d.LoopDetail
		}
		if newest.IsZero() || obs.LastSeen.After(newest) ||
			(obs.LastSeen.Equal(newest) && (protocolPriority[protocol] > protocolPriority[newestProtocol] ||
				(protocolPriority[protocol] == protocolPriority[newestProtocol] && protocol < newestProtocol))) {
			newest = obs.LastSeen
			newestProtocol = protocol
		}
	}

	// Present protocols highest priority first, matching V1.3 output ordering.
	effective.Protocols = append(effective.Protocols[:0], protocols...)
	sort.Slice(effective.Protocols, func(i, j int) bool {
		pi, pj := protocolPriority[effective.Protocols[i]], protocolPriority[effective.Protocols[j]]
		if pi == pj {
			return effective.Protocols[i] < effective.Protocols[j]
		}
		return pi > pj
	})
	if !newest.IsZero() {
		effective.LastSeen = newest.Format("15:04:05")
	}
	if newestProtocol != "" {
		effective.Extra["last_protocol"] = newestProtocol
	}
	protocolLastSeen := make(map[string]string, len(observations))
	for protocol, obs := range observations {
		if obs != nil && !obs.LastSeen.IsZero() {
			protocolLastSeen[protocol] = obs.LastSeen.Format("15:04:05")
		}
	}
	if len(protocolLastSeen) > 0 {
		effective.Extra["protocol_last_seen"] = protocolLastSeen
	}
	return effective, newest, newestProtocol
}

func (s *announcementStore) snapshot() model.Result {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.currentTime()
	out := make([]model.Device, 0, len(s.devices))
	for key, entry := range s.devices {
		if entry == nil || len(entry.Observations) == 0 {
			delete(s.devices, key)
			continue
		}
		for protocol, obs := range entry.Observations {
			if obs == nil || obs.LastSeen.IsZero() || now.Sub(obs.LastSeen) > protocolTTL(protocol) {
				delete(entry.Observations, protocol)
			}
		}
		if len(entry.Observations) == 0 {
			delete(s.devices, key)
			continue
		}
		d, _, _ := buildEffectiveDevice(entry.Observations)
		out = append(out, d)
	}
	return model.Result{Devices: out}
}

func GetAnnouncementDevicesSnapshot() model.Result {
	return announced.snapshot()
}

func localIPv4s() []net.IP {
	seen := map[string]struct{}{}
	var out []net.IP
	ifaces, _ := net.Interfaces()
	for _, iface := range ifaces {
		if iface.Flags&net.FlagUp == 0 || iface.Flags&net.FlagLoopback != 0 {
			continue
		}
		addrs, _ := iface.Addrs()
		for _, a := range addrs {
			var ip net.IP
			switch v := a.(type) {
			case *net.IPNet:
				ip = v.IP
			case *net.IPAddr:
				ip = v.IP
			}
			if ip == nil || ip.To4() == nil || ip.IsLoopback() {
				continue
			}
			key := ip.String()
			if _, ok := seen[key]; ok {
				continue
			}
			seen[key] = struct{}{}
			out = append(out, ip.To4())
		}
	}
	return out
}

func classifyVendor(d model.Device, protocol string) string {
	if v := strings.TrimSpace(d.Vendor); v != "" && !strings.EqualFold(v, "unknown") && !strings.EqualFold(v, "generic") {
		return v
	}
	// Deliberately exclude hostname/SSID: user-controlled names must not
	// accidentally classify a generic device as a vendor product.
	h := strings.ToLower(strings.Join([]string{d.Model, d.Platform, d.Version, d.Firmware, d.Desc}, " "))
	rules := []struct {
		markers []string
		vendor  string
	}{
		{[]string{"jms", "j-m-s", "abo jaser", "abojaser", "sk724g", "sk 724g", "sk super"}, "JMS Devices"},
		{[]string{"ubiquiti", "ubnt", "airmax", "airos", "unifi", "nanostation", "litebeam", "powerbeam", "rocket", "nanobeam"}, "Ubiquiti"},
		{[]string{"mikrotik", "routeros", "routerboard", "swos"}, "MikroTik"},
		{[]string{"cisco", "ios xe", "catalyst", "meraki"}, "Cisco"},
		{[]string{"openwrt", "lede"}, "OpenWrt"},
		{[]string{"tp-link", "tplink"}, "TP-Link"},
		{[]string{"d-link", "dlink"}, "D-Link"},
		{[]string{"huawei"}, "Huawei"},
		{[]string{"zte"}, "ZTE"},
	}
	for _, rule := range rules {
		for _, marker := range rule.markers {
			if strings.Contains(h, marker) {
				return rule.vendor
			}
		}
	}
	switch strings.ToUpper(protocol) {
	case "UBNT":
		return "Ubiquiti"
	case "MNDP":
		return "MikroTik"
	case "CDP":
		return "Cisco"
	default:
		return "Unknown"
	}
}
