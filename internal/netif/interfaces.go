package netif

import (
	"strings"

	"github.com/google/gopacket/pcap"
)

type InterfaceInfo struct {
	DisplayName string `json:"name"`
	NPFName     string `json:"npf"`
}

// LoadInterfaces follows the JMS capture selection policy: physical/usable
// capture adapters are retained while common loopback, virtualization, tunnel,
// Bluetooth and filter pseudo-adapters are excluded. This reduces duplicate
// observations and Npcap capture failures without changing Core-X APIs.
func LoadInterfaces() ([]InterfaceInfo, error) {
	devs, err := pcap.FindAllDevs()
	if err != nil {
		return nil, err
	}

	excluded := []string{
		"loopback", "npcap loopback", "vmware", "virtual", "hyper-v", "bluetooth",
		"tunnel", "teredo", "isatap", "pseudo", "wfp ", "qos packet scheduler",
		"kernel debug", "debugger", "vpn", "lightweight filter",
	}
	var list []InterfaceInfo
	for _, d := range devs {
		display := strings.TrimSpace(d.Description)
		if display == "" {
			display = d.Name
		}
		blob := strings.ToLower(d.Name + " " + display)
		skip := false
		for _, token := range excluded {
			if strings.Contains(blob, token) {
				skip = true
				break
			}
		}
		if skip {
			continue
		}

		for _, addr := range d.Addresses {
			if addr.IP != nil && !addr.IP.IsLoopback() {
				display += " — " + addr.IP.String()
				break
			}
		}
		list = append(list, InterfaceInfo{DisplayName: display, NPFName: d.Name})
	}
	return list, nil
}
