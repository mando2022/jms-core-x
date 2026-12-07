package sniffer

import (
	"encoding/binary"
	"log"
	"net"
	"time"

	"discoverypro/internal/model"
)

const (
	mndpPort       = 5678
	mndpScanPeriod = 10 * time.Second
)

var mndpProbe = []byte{0, 0, 0, 0}

func StartMndpDiscovery() { go runMndpDiscovery() }

func runMndpDiscovery() {
	// Passive advertisements use UDP/5678.
	go runMndpPassiveListener()

	// Active probes use one bound socket per local IPv4 so Windows route
	// selection cannot silently restrict discovery to a single adapter.
	ips := localIPv4s()
	if len(ips) == 0 {
		ips = []net.IP{net.IPv4zero}
	}
	for _, ip := range ips {
		ipCopy := append(net.IP(nil), ip...)
		go runMndpActiveSocket(ipCopy)
	}
}

func runMndpPassiveListener() {
	conn, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4zero, Port: mndpPort})
	if err != nil {
		log.Printf("[MNDP] passive UDP/5678 listener unavailable: %v", err)
		return
	}
	defer conn.Close()
	_ = conn.SetReadBuffer(256 * 1024)
	log.Printf("[MNDP] passive listener active on %s", conn.LocalAddr())
	readMNDP(conn)
}

func runMndpActiveSocket(localIP net.IP) {
	conn, err := net.ListenUDP("udp4", &net.UDPAddr{IP: localIP, Port: 0})
	if err != nil {
		log.Printf("[MNDP] active socket %s unavailable: %v", localIP, err)
		return
	}
	defer conn.Close()
	_ = conn.SetReadBuffer(256 * 1024)
	if err := enableBroadcast(conn); err != nil {
		log.Printf("[MNDP] broadcast option %s failed: %v", localIP, err)
	}

	go func() {
		dst := &net.UDPAddr{IP: net.IPv4bcast, Port: mndpPort}
		send := func() {
			_, _ = conn.WriteToUDP(mndpProbe, dst)
			_, _ = conn.WriteToUDP(mndpProbe, dst)
		}
		send()
		t := time.NewTicker(mndpScanPeriod)
		defer t.Stop()
		for range t.C {
			send()
		}
	}()
	log.Printf("[MNDP] active discovery socket %s", conn.LocalAddr())
	readMNDP(conn)
}

func readMNDP(conn *net.UDPConn) {
	buf := make([]byte, 65535)
	for {
		n, src, err := conn.ReadFromUDP(buf)
		if err != nil {
			return
		}
		if d, ok := parseMNDPPacket(buf[:n], src.IP.String()); ok {
			announced.upsert("MNDP", d)
		}
	}
}

func parseMNDPPacket(data []byte, sourceIP string) (model.Device, bool) {
	if len(data) < 8 {
		return model.Device{}, false
	}
	d := model.Device{IPv4: sourceIP, SourceIP: sourceIP, Vendor: "MikroTik", Type: "MikroTik", Extra: map[string]any{}, Protocols: []string{"MNDP"}}
	offset, known := 4, 0
	for offset+4 <= len(data) {
		t := binary.BigEndian.Uint16(data[offset : offset+2])
		length := int(binary.BigEndian.Uint16(data[offset+2 : offset+4]))
		offset += 4
		if length > len(data)-offset {
			break
		}
		value := data[offset : offset+length]
		offset += length
		known++
		switch t {
		case 1:
			if len(value) >= 6 {
				d.MAC = normalizeMAC(net.HardwareAddr(value[:6]).String())
			}
		case 5:
			d.Hostname = cleanText(value)
		case 7:
			d.Version = cleanText(value)
		case 8:
			d.Platform = cleanText(value)
		case 10:
			if len(value) >= 4 {
				d.Extra["uptime_sec"] = uint64(binary.LittleEndian.Uint32(value[:4]))
			}
		case 11:
			d.Extra["software_id"] = cleanText(value)
		case 12:
			d.Model = cleanText(value)
		case 14:
			d.Port = cleanText(value)
		case 15:
			d.Desc = cleanText(value)
		case 16:
			if len(value) == 4 {
				d.IPv4 = net.IP(value).String()
			}
		}
	}
	if known == 0 || (d.MAC == "" && d.Hostname == "" && !validIPv4(sourceIP)) {
		return model.Device{}, false
	}
	return d, true
}
