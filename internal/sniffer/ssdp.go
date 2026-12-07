package sniffer

import (
	"log"
	"net"
	"strings"
	"time"

	"discoverypro/internal/model"
)

const (
	ssdpGroup      = "239.255.255.250"
	ssdpPort       = 1900
	ssdpScanPeriod = 20 * time.Second
	ssdpWindow     = 2400 * time.Millisecond
)

var ssdpRequest = []byte("M-SEARCH * HTTP/1.1\r\nHOST: 239.255.255.250:1900\r\nMAN: \"ssdp:discover\"\r\nMX: 2\r\nST: ssdp:all\r\n\r\n")

func StartSSDPDiscovery() { go runSSDPDiscovery() }

func runSSDPDiscovery() {
	scan := func() {
		ips := localIPv4s()
		if len(ips) == 0 {
			ips = []net.IP{net.IPv4zero}
		}
		for _, ip := range ips {
			scanSSDPOnIP(ip)
		}
	}
	scan()
	t := time.NewTicker(ssdpScanPeriod)
	defer t.Stop()
	for range t.C {
		scan()
	}
}

func scanSSDPOnIP(localIP net.IP) {
	conn, err := net.ListenUDP("udp4", &net.UDPAddr{IP: localIP, Port: 0})
	if err != nil {
		return
	}
	defer conn.Close()
	_ = conn.SetReadBuffer(256 * 1024)
	dst := &net.UDPAddr{IP: net.ParseIP(ssdpGroup), Port: ssdpPort}
	_, _ = conn.WriteToUDP(ssdpRequest, dst)
	time.Sleep(100 * time.Millisecond)
	_, _ = conn.WriteToUDP(ssdpRequest, dst)
	deadline := time.Now().Add(ssdpWindow)
	buf := make([]byte, 65535)
	for time.Now().Before(deadline) {
		_ = conn.SetReadDeadline(time.Now().Add(200 * time.Millisecond))
		n, src, err := conn.ReadFromUDP(buf)
		if err != nil {
			if ne, ok := err.(net.Error); ok && ne.Timeout() {
				continue
			}
			break
		}
		if d, ok := parseSSDPPacket(buf[:n], src.IP.String()); ok {
			announced.upsert("SSDP", d)
		}
	}
	log.Printf("[SSDP] scan complete on %s", localIP)
}

func parseSSDPPacket(data []byte, sourceIP string) (model.Device, bool) {
	text := strings.ReplaceAll(string(data), "\r\n", "\n")
	var lines []string
	for _, line := range strings.Split(text, "\n") {
		if s := strings.TrimSpace(line); s != "" {
			lines = append(lines, s)
		}
	}
	if len(lines) == 0 || !(strings.HasPrefix(lines[0], "HTTP/") || strings.HasPrefix(strings.ToUpper(lines[0]), "NOTIFY")) {
		return model.Device{}, false
	}
	headers := map[string]string{}
	for _, line := range lines[1:] {
		if i := strings.Index(line, ":"); i >= 0 {
			headers[strings.ToLower(strings.TrimSpace(line[:i]))] = strings.TrimSpace(line[i+1:])
		}
	}
	if !validIPv4(sourceIP) {
		return model.Device{}, false
	}
	server := headers["server"]
	st := headers["st"]
	if st == "" {
		st = headers["nt"]
	}
	usn := headers["usn"]
	location := headers["location"]
	d := model.Device{
		IPv4: sourceIP, SourceIP: sourceIP, Hostname: st, Model: st,
		Version: server, Desc: "UPnP/SSDP device", Type: "SSDP",
		Extra: map[string]any{"location": location, "usn": usn}, Protocols: []string{"SSDP"},
	}
	if d.Hostname == "" {
		d.Hostname = usn
	}
	d.Vendor = classifyVendor(d, "SSDP")
	return d, true
}
