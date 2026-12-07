package sniffer

import (
	"encoding/binary"
	"log"
	"net"
	"regexp"
	"strings"
	"sync"
	"time"

	"discoverypro/internal/model"
)

var (
	ubntMu   sync.Mutex
	ubntDevs = make(map[string]*model.Device)
	ubntSeen = make(map[string]time.Time)
)

const (
	ubntPort       = 10001
	ubntScanPeriod = 10 * time.Second
	ubntTTL        = 5 * time.Minute
)

var (
	ubntProbeV1  = []byte{0x01, 0x00, 0x00, 0x00}
	ubntProbeV2  = []byte{0x02, 0x08, 0x00, 0x00} // existing Core-X compatibility probe
	loopTokenRE  = regexp.MustCompile(`(?i)\b(?:WAN|LAN\s*[-_]?\s*\d+|ETH(?:ERNET)?\s*[-_]?\s*\d+|PORT\s*[-_]?\s*\d+)\b`)
	loopWordRE   = regexp.MustCompile(`(?i)\bLOOP\b`)
	normalWordRE = regexp.MustCompile(`(?i)\bNORMAL\b`)
)

func StartUbntDiscovery() { go runUbntDiscovery() }

func GetUbntDevicesSnapshot() []model.Device {
	ubntMu.Lock()
	defer ubntMu.Unlock()
	now := time.Now()
	out := make([]model.Device, 0, len(ubntDevs))
	for mac, dev := range ubntDevs {
		ts, ok := ubntSeen[mac]
		if !ok || now.Sub(ts) > ubntTTL {
			delete(ubntDevs, mac)
			delete(ubntSeen, mac)
			continue
		}
		copy := *dev
		copy.LastSeen = ts.Format("15:04:05")
		out = append(out, copy)
	}
	return out
}

func runUbntDiscovery() {
	ips := localIPv4s()
	if len(ips) == 0 {
		ips = []net.IP{net.IPv4zero}
	}
	for _, ip := range ips {
		ipCopy := append(net.IP(nil), ip...)
		go runUbntSocket(ipCopy)
	}
}

func runUbntSocket(localIP net.IP) {
	conn, err := net.ListenUDP("udp4", &net.UDPAddr{IP: localIP, Port: 0})
	if err != nil {
		log.Printf("[UBNT] listen %s failed: %v", localIP, err)
		return
	}
	defer conn.Close()
	_ = conn.SetReadBuffer(256 * 1024)
	if err := enableBroadcast(conn); err != nil {
		log.Printf("[UBNT] broadcast option %s failed: %v", localIP, err)
	}
	log.Printf("[UBNT] discovery socket %s", conn.LocalAddr())

	dst := &net.UDPAddr{IP: net.IPv4bcast, Port: ubntPort}
	go func() {
		send := func() {
			_, _ = conn.WriteToUDP(ubntProbeV1, dst)
			_, _ = conn.WriteToUDP(ubntProbeV1, dst)
			_, _ = conn.WriteToUDP(ubntProbeV2, dst)
		}
		send()
		t := time.NewTicker(ubntScanPeriod)
		defer t.Stop()
		for range t.C {
			send()
		}
	}()

	buf := make([]byte, 65535)
	for {
		n, src, err := conn.ReadFromUDP(buf)
		if err != nil {
			log.Printf("[UBNT] read %s failed: %v", localIP, err)
			continue
		}
		if d, ok := parseUbntPacket(buf[:n], src.IP.String()); ok {
			storeUBNT(d)
			announced.upsert("UBNT", d)
		}
	}
}

func parseUbntPacket(data []byte, sourceIP string) (model.Device, bool) {
	if len(data) < 4 {
		return model.Device{}, false
	}
	version, command := data[0], data[1]
	if version > 2 || (command != 0 && command != 6 && command != 9 && command != 11) {
		return model.Device{}, false
	}
	payloadLen := int(binary.BigEndian.Uint16(data[2:4]))
	if payloadLen > len(data)-4 {
		payloadLen = len(data) - 4
	}
	if payloadLen < 0 {
		return model.Device{}, false
	}
	payload := data[4 : 4+payloadLen]
	d := model.Device{SourceIP: sourceIP, Type: "ubnt", Vendor: "Ubiquiti", Extra: map[string]any{}, Protocols: []string{"UBNT"}}
	offset := 0
	for offset+3 <= len(payload) {
		t := payload[offset]
		length := int(binary.BigEndian.Uint16(payload[offset+1 : offset+3]))
		offset += 3
		if length < 0 || offset+length > len(payload) {
			break
		}
		value := payload[offset : offset+length]
		offset += length
		switch t {
		case 1:
			if len(value) >= 6 {
				d.MAC = normalizeMAC(net.HardwareAddr(value[:6]).String())
			}
		case 2:
			if len(value) >= 10 {
				if d.MAC == "" {
					d.MAC = normalizeMAC(net.HardwareAddr(value[:6]).String())
				}
				d.IPv4 = net.IP(value[6:10]).String()
			}
		case 3:
			text := cleanText(value)
			d.Version = text
			d.Extra["details"] = text
			d.LoopStatus, d.LoopDetail = parseReportedLoopState(text)
		case 4:
			if len(value) >= 4 {
				d.Extra["uptime_sec"] = uint64(binary.BigEndian.Uint32(value[:4]))
			}
		case 10:
			d.Firmware = cleanText(value)
			if d.Version == "" {
				d.Version = d.Firmware
			}
		case 11:
			d.Hostname = cleanText(value)
		case 12:
			d.Platform = cleanText(value)
		case 13:
			d.SSID = cleanText(value)
		case 20:
			d.Model = cleanText(value)
		}
	}
	if d.MAC == "" && d.IPv4 == "" && d.Hostname == "" {
		return model.Device{}, false
	}
	if d.IPv4 == "" && validIPv4(sourceIP) {
		d.IPv4 = sourceIP
	}
	// H724G can append NORMAL/LOOP information to TLV 3. Preserve the raw
	// details in Version/Extra while exposing a clean firmware identity, exactly
	// as JMS does for presentation.
	if d.Firmware == "" && d.Version != "" {
		d.Firmware = firmwareIdentity(d.Version)
	}
	if d.Hostname == "" && d.Model != "" {
		d.Hostname = d.Model
	}
	var parts []string
	if d.Model != "" {
		parts = append(parts, d.Model)
	}
	if d.Firmware != "" {
		parts = append(parts, d.Firmware)
	} else if d.Version != "" {
		parts = append(parts, firmwareIdentity(d.Version))
	}
	d.Desc = strings.Join(parts, " | ")
	if d.Desc == "" {
		d.Desc = "Ubiquiti Device"
	}
	d.Port = "10001"
	d.Iface = "UBNT Discovery"
	d.Vendor = classifyVendor(d, "UBNT")
	return d, true
}

func parseReportedLoopState(details string) (string, string) {
	text := strings.TrimSpace(details)
	if text == "" {
		return "", ""
	}
	if loopWordRE.MatchString(text) {
		seen := map[string]struct{}{}
		var ports []string
		for _, raw := range loopTokenRE.FindAllString(text, -1) {
			p := strings.ToUpper(raw)
			p = strings.NewReplacer(" ", "", "-", "", "_", "").Replace(p)
			p = strings.Replace(p, "ETHERNET", "ETH", 1)
			if _, ok := seen[p]; !ok {
				seen[p] = struct{}{}
				ports = append(ports, p)
			}
		}
		return "LOOP", strings.Join(ports, ", ")
	}
	if normalWordRE.MatchString(text) {
		return "NORMAL", ""
	}
	return "", ""
}

func firmwareIdentity(details string) string {
	upper := strings.ToUpper(details)
	cut := len(details)
	for _, token := range []string{" NORMAL", " LOOP"} {
		if i := strings.Index(upper, token); i >= 0 && i < cut {
			cut = i
		}
	}
	return strings.Trim(strings.TrimSpace(details[:cut]), "|,;:- ")
}

func storeUBNT(d model.Device) {
	if d.MAC == "" {
		return
	}
	now := time.Now()
	ubntMu.Lock()
	defer ubntMu.Unlock()
	copy := d
	copy.LastSeen = now.Format("15:04:05")
	ubntDevs[d.MAC] = &copy
	ubntSeen[d.MAC] = now
	log.Printf("[UBNT] %s @ %s (%s) state=%s", d.MAC, d.IPv4, d.Desc, d.LoopStatus)
}
