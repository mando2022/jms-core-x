package discovery

import (
	"net"
	"sort"
	"strconv"
	"strings"
)

type NetworkInfo struct {
	IfaceName string `json:"iface_name"`
	Label     string `json:"label"`
	CIDR      string `json:"cidr"`
	Auto      bool   `json:"auto"`
}

func isRealInterface(iface net.Interface) bool {
	name := strings.ToLower(iface.Name)
	blacklist := []string{
		"vmnet", "vbox", "virtual", "hyper", "docker", "bridge",
		"tunnel", "tap", "tun", "loopback", "wi-fi direct", "wifi direct",
		"hosted", "hamachi", "zerotier",
	}
	for _, b := range blacklist {
		if strings.Contains(name, b) {
			return false
		}
	}
	if iface.Flags&net.FlagUp == 0 || iface.Flags&net.FlagLoopback != 0 || len(iface.HardwareAddr) == 0 {
		return false
	}
	return true
}

func isPrivateIPv4(ip net.IP) bool {
	if ip == nil || ip.To4() == nil {
		return false
	}
	ip4 := ip.To4()
	switch {
	case ip4[0] == 10:
		return true
	case ip4[0] == 172 && ip4[1] >= 16 && ip4[1] <= 31:
		return true
	case ip4[0] == 192 && ip4[1] == 168:
		return true
	default:
		return false
	}
}

// cidrFromIPNet preserves the real adapter mask. The previous implementation
// forced every interface to /24, which could silently omit hosts on /23, /22,
// or other valid LAN masks.
func cidrFromIPNet(ipNet *net.IPNet) string {
	if ipNet == nil || ipNet.IP == nil || ipNet.IP.To4() == nil {
		return ""
	}
	ones, bits := ipNet.Mask.Size()
	if bits != 32 || ones < 0 {
		return ""
	}
	networkIP := ipNet.IP.To4().Mask(ipNet.Mask)
	return networkIP.String() + "/" + strconv.Itoa(ones)
}

func ListNetworks() []NetworkInfo {
	ifaces, _ := net.Interfaces()
	var nets []NetworkInfo
	seen := map[string]bool{}

	for _, iface := range ifaces {
		if !isRealInterface(iface) {
			continue
		}
		addrs, _ := iface.Addrs()
		for _, a := range addrs {
			ipNet, ok := a.(*net.IPNet)
			if !ok || !isPrivateIPv4(ipNet.IP) {
				continue
			}
			cidr := cidrFromIPNet(ipNet)
			if cidr == "" {
				continue
			}
			key := iface.Name + "|" + cidr
			if seen[key] {
				continue
			}
			seen[key] = true
			nets = append(nets, NetworkInfo{
				IfaceName: iface.Name,
				Label:     iface.Name + " " + cidr,
				CIDR:      cidr,
				Auto:      false,
			})
		}
	}

	sort.Slice(nets, func(i, j int) bool {
		if nets[i].IfaceName == nets[j].IfaceName {
			return nets[i].CIDR < nets[j].CIDR
		}
		return nets[i].IfaceName < nets[j].IfaceName
	})
	if len(nets) > 0 {
		nets[0].Auto = true
	}
	return nets
}
