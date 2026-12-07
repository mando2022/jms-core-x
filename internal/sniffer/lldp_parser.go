package sniffer

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"net"
	"strings"

	"discoverypro/internal/model"
)

const lldpEtherType = 0x88cc

var vlanEtherTypes = map[uint16]bool{0x8100: true, 0x88a8: true, 0x9100: true}
var cdpDestination = []byte{0x01, 0x00, 0x0c, 0xcc, 0xcc, 0xcc}

func decodeEthernetFrame(frame []byte) (dst, src []byte, etherType uint16, payload []byte, ok bool) {
	if len(frame) < 14 {
		return nil, nil, 0, nil, false
	}
	dst, src = frame[:6], frame[6:12]
	etherType = binary.BigEndian.Uint16(frame[12:14])
	offset := 14
	for vlanEtherTypes[etherType] {
		if len(frame) < offset+4 {
			return nil, nil, 0, nil, false
		}
		etherType = binary.BigEndian.Uint16(frame[offset+2 : offset+4])
		offset += 4
	}
	if offset > len(frame) {
		return nil, nil, 0, nil, false
	}
	return dst, src, etherType, frame[offset:], true
}

func parseLLDPID(subtype byte, raw []byte) string {
	if (subtype == 3 || subtype == 4 || subtype == 5) && len(raw) == 6 {
		return normalizeMAC(net.HardwareAddr(raw).String())
	}
	return cleanText(raw)
}

var lldpCaps = []struct {
	bit  uint16
	name string
}{
	{1, "Other"}, {2, "Repeater"}, {4, "Bridge"}, {8, "WLAN AP"},
	{16, "Router"}, {32, "Telephone"}, {64, "DOCSIS"}, {128, "Station"},
	{256, "C-VLAN"}, {512, "S-VLAN"}, {1024, "2-port MAC Relay"},
}

func parseLLDPPayload(payload []byte, sourceMAC string) (model.Device, bool) {
	d := model.Device{MAC: normalizeMAC(sourceMAC), Type: "Unknown", Extra: map[string]any{}}
	offset := 0
	sawEnd := false
	for offset+2 <= len(payload) {
		header := binary.BigEndian.Uint16(payload[offset : offset+2])
		offset += 2
		t, length := header>>9, int(header&0x01ff)
		if offset+length > len(payload) {
			return model.Device{}, false
		}
		value := payload[offset : offset+length]
		offset += length
		if t == 0 {
			sawEnd = true
			break
		}
		switch t {
		case 1:
			if len(value) > 0 {
				d.ChassisID = parseLLDPID(value[0], value[1:])
				if d.MAC == "" {
					d.MAC = normalizeMAC(d.ChassisID)
				}
			}
		case 2:
			if len(value) > 0 {
				d.Port = parseLLDPID(value[0], value[1:])
			}
		case 3:
			if len(value) >= 2 {
				d.Extra["ttl"] = fmt.Sprintf("%d", binary.BigEndian.Uint16(value[:2]))
			}
		case 4:
			d.Desc = cleanText(value)
		case 5:
			d.Hostname = cleanText(value)
		case 6:
			text := cleanText(value)
			if text != "" {
				if d.Desc == "" {
					d.Desc = text
				}
				d.Model = strings.TrimSpace(strings.Split(text, "\n")[0])
				d.Extra["system_description"] = text
			}
		case 7:
			if len(value) >= 4 {
				available := binary.BigEndian.Uint16(value[:2])
				enabled := binary.BigEndian.Uint16(value[2:4])
				mask := enabled
				if mask == 0 {
					mask = available
				}
				var names []string
				for _, c := range lldpCaps {
					if mask&c.bit != 0 {
						names = append(names, c.name)
					}
				}
				d.Capabilities = strings.Join(names, ", ")
			}
		case 8:
			if len(value) >= 2 {
				addrLen := int(value[0])
				if addrLen >= 2 && 1+addrLen <= len(value) {
					family := value[1]
					addr := value[2 : 1+addrLen]
					if family == 1 && len(addr) == 4 {
						d.IPv4 = net.IP(addr).String()
					} else if family == 2 && len(addr) == 16 {
						d.IPv6 = net.IP(addr).String()
					}
				}
			}
		case 127:
			if len(value) >= 4 {
				oui := value[:3]
				subtype := value[3]
				if bytes.Equal(oui, []byte{0, 0x12, 0x0f}) {
					d.Extra["org_tlv"] = fmt.Sprintf("IEEE 802.3/%d", subtype)
				} else if bytes.Equal(oui, []byte{0, 0x80, 0xc2}) {
					d.Extra["org_tlv"] = fmt.Sprintf("IEEE 802.1/%d", subtype)
				}
			}
		}
	}
	if !sawEnd && offset < len(payload) {
		return model.Device{}, false
	}
	if d.MAC == "" && d.ChassisID == "" && d.Hostname == "" && d.IPv4 == "" {
		return model.Device{}, false
	}
	d.Vendor = classifyVendor(d, "LLDP")
	d.Type = detectDeviceTypeRich(d)
	d.Protocols = []string{"LLDP"}
	return d, true
}

func parseLLDPFrame(frame []byte) (model.Device, bool) {
	_, src, etherType, payload, ok := decodeEthernetFrame(frame)
	if !ok || etherType != lldpEtherType {
		return model.Device{}, false
	}
	return parseLLDPPayload(payload, normalizeMAC(net.HardwareAddr(src).String()))
}

var cdpCaps = []struct {
	bit  uint32
	name string
}{
	{0x01, "Router"}, {0x02, "Transparent Bridge"}, {0x04, "Source Route Bridge"}, {0x08, "Switch"}, {0x10, "Host"}, {0x20, "IGMP"}, {0x40, "Repeater"}, {0x80, "VoIP Phone"},
}

func parseCDPAddresses(value []byte) string {
	if len(value) < 4 {
		return ""
	}
	count := binary.BigEndian.Uint32(value[:4])
	offset := 4
	if count > 32 {
		count = 32
	}
	for i := uint32(0); i < count; i++ {
		if offset+2 > len(value) {
			break
		}
		protocolType, protocolLen := value[offset], int(value[offset+1])
		offset += 2
		if offset+protocolLen+2 > len(value) {
			break
		}
		protocol := value[offset : offset+protocolLen]
		offset += protocolLen
		addrLen := int(binary.BigEndian.Uint16(value[offset : offset+2]))
		offset += 2
		if offset+addrLen > len(value) {
			break
		}
		addr := value[offset : offset+addrLen]
		offset += addrLen
		if addrLen == 4 && ((len(protocol) == 1 && protocol[0] == 0xcc) || protocolType == 1 || protocolType == 2) {
			return net.IP(addr).String()
		}
	}
	return ""
}

func parseCDPFrame(frame []byte) (model.Device, bool) {
	if len(frame) < 26 || !bytes.Equal(frame[:6], cdpDestination) {
		return model.Device{}, false
	}
	source := normalizeMAC(net.HardwareAddr(frame[6:12]).String())
	payload := frame[14:]
	snap := []byte{0xaa, 0xaa, 0x03, 0, 0, 0x0c, 0x20, 0}
	max := 16
	if len(payload) < max {
		max = len(payload)
	}
	snapOffset := -1
	for i := 0; i+len(snap) <= max; i++ {
		if bytes.Equal(payload[i:i+len(snap)], snap) {
			snapOffset = i
			break
		}
	}
	if snapOffset < 0 {
		return model.Device{}, false
	}
	cdp := payload[snapOffset+len(snap):]
	if len(cdp) < 4 || (cdp[0] != 1 && cdp[0] != 2) {
		return model.Device{}, false
	}
	d := model.Device{MAC: source, Vendor: "Cisco", Type: "Cisco", Extra: map[string]any{"ttl": fmt.Sprintf("%d", cdp[1])}, Protocols: []string{"CDP"}}
	offset := 4
	for offset+4 <= len(cdp) {
		t := binary.BigEndian.Uint16(cdp[offset : offset+2])
		length := int(binary.BigEndian.Uint16(cdp[offset+2 : offset+4]))
		if length < 4 || offset+length > len(cdp) {
			break
		}
		value := cdp[offset+4 : offset+length]
		offset += length
		switch t {
		case 1:
			d.Hostname = cleanText(value)
		case 2:
			d.IPv4 = parseCDPAddresses(value)
		case 3:
			d.Port = cleanText(value)
		case 4:
			if len(value) >= 4 {
				mask := binary.BigEndian.Uint32(value[:4])
				var names []string
				for _, c := range cdpCaps {
					if mask&c.bit != 0 {
						names = append(names, c.name)
					}
				}
				d.Capabilities = strings.Join(names, ", ")
			}
		case 5:
			text := cleanText(value)
			if text != "" {
				d.Version = strings.Split(text, "\n")[0]
				d.Desc = text
			}
		case 6:
			d.Platform = cleanText(value)
			d.Model = d.Platform
		case 0x0a:
			if len(value) >= 2 {
				d.Extra["native_vlan"] = int(binary.BigEndian.Uint16(value[:2]))
			}
		}
	}
	if d.Hostname == "" && d.IPv4 == "" && d.MAC == "" {
		return model.Device{}, false
	}
	return d, true
}

func detectDeviceTypeRich(d model.Device) string {
	s := strings.ToLower(strings.Join([]string{d.Hostname, d.Desc, d.Model, d.Platform, d.Version, d.Firmware}, " "))
	switch {
	case strings.Contains(s, "openwrt"):
		return "OpenWRT"
	case strings.Contains(s, "mikrotik") || strings.Contains(s, "routeros"):
		return "MikroTik"
	case strings.Contains(s, "ubnt") || strings.Contains(s, "ubiquiti") || strings.Contains(s, "airmax"):
		return "Ubiquiti"
	case strings.Contains(s, "cisco") || strings.Contains(s, "catalyst"):
		return "Cisco"
	default:
		return "Unknown"
	}
}
