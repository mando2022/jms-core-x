package sniffer

import (
	"encoding/binary"
	"log"
	"net"
	"strconv"
	"strings"
	"sync"
	"time"

	"discoverypro/internal/model"
	"discoverypro/internal/netif"

	"github.com/google/gopacket"
	"github.com/google/gopacket/pcap"
)

var (
	devicesMu    sync.Mutex
	devices      = make(map[string]*model.Device) // legacy LLDP-only snapshot
	lastSeen     = make(map[string]time.Time)
	activeIfaces []netif.InterfaceInfo
)

// Start keeps the historic Core-X public API, but the capture engine is now
// JMS-style multi-protocol passive capture: VLAN-aware LLDP + CDP.
func Start(ifaces []netif.InterfaceInfo) {
	activeIfaces = ifaces
	for _, inf := range ifaces {
		go runSniffer(inf.NPFName, inf.DisplayName)
	}
}

func GetInterfaces() []netif.InterfaceInfo { return activeIfaces }

// GetDevicesSnapshot remains LLDP-only for backwards compatibility with the
// existing /api/devices endpoint. New code should use GetAnnouncementDevicesSnapshot.
func GetDevicesSnapshot() model.Result {
	devicesMu.Lock()
	defer devicesMu.Unlock()
	now := time.Now()
	const ttl = 2 * time.Minute
	out := make([]model.Device, 0, len(devices))
	for mac, d := range devices {
		ts := lastSeen[mac]
		if now.Sub(ts) > ttl {
			delete(devices, mac)
			delete(lastSeen, mac)
			continue
		}
		name := strings.ToLower(d.Hostname)
		desc := strings.ToLower(d.Desc)
		if strings.Contains(desc, "windows") || strings.Contains(desc, "intel64") ||
			strings.Contains(desc, "genuineintel") || strings.Contains(desc, "microsoft") ||
			strings.Contains(name, "windows") {
			continue
		}
		copy := *d
		copy.LastSeen = ts.Format("15:04:05")
		out = append(out, copy)
	}
	return model.Result{Devices: out}
}

func runSniffer(npfName, displayName string) {
	handle, err := pcap.OpenLive(npfName, 65535, true, pcap.BlockForever)
	if err != nil {
		log.Printf("pcap error on %s: %v\n", npfName, err)
		return
	}
	defer handle.Close()

	// JMS captures multicast/broadcast and decides protocol after decoding the
	// Ethernet/VLAN envelope. This allows tagged LLDP and CDP to be recognized.
	if err := handle.SetBPFFilter("ether multicast or ether broadcast"); err != nil {
		log.Printf("BPF error on %s: %v\n", npfName, err)
	}
	log.Printf("Passive discovery started on %s (LLDP/CDP, VLAN-aware)\n", npfName)

	src := gopacket.NewPacketSource(handle, handle.LinkType())
	for pkt := range src.Packets() {
		frame := pkt.Data()
		if d, ok := parseLLDPFrame(frame); ok {
			d.Iface = displayName
			annotateSupportEnvelope(&d, frame)
			storeLegacyLLDP(d)
			announced.upsert("LLDP", d)
			continue
		}
		if d, ok := parseCDPFrame(frame); ok {
			d.Iface = displayName
			annotateSupportEnvelope(&d, frame)
			announced.upsert("CDP", d)
		}
	}
}

func storeLegacyLLDP(d model.Device) {
	if d.MAC == "" {
		return
	}
	now := time.Now()
	devicesMu.Lock()
	defer devicesMu.Unlock()
	copy := d
	copy.Protocols = []string{"LLDP"}
	copy.LastSeen = now.Format("15:04:05")
	devices[d.MAC] = &copy
	lastSeen[d.MAC] = now
}

// Preserve capture envelope separately from LLDP chassis/port identity.
func annotateSupportEnvelope(d *model.Device, frame []byte) {
	if len(frame) < 14 {
		return
	}
	if d.Extra == nil {
		d.Extra = map[string]any{}
	}
	d.Extra["source_mac"] = net.HardwareAddr(frame[6:12]).String()
	ether := binary.BigEndian.Uint16(frame[12:14])
	offset := 14
	tags := []string{}
	for vlanEtherTypes[ether] {
		if len(frame) < offset+4 {
			return
		}
		tags = append(tags, strconv.Itoa(int(binary.BigEndian.Uint16(frame[offset:offset+2])&0x0fff)))
		ether = binary.BigEndian.Uint16(frame[offset+2 : offset+4])
		offset += 4
	}
	d.Extra["capture_vlan"] = strings.Join(tags, "/")
}
