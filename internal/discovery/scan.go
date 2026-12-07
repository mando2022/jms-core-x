package discovery

import (
	"encoding/binary"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"runtime"
	"sort"
	"strings"
	"sync"
	"time"

	"discoverypro/internal/maintenance"
	"discoverypro/internal/trusted"
)

// ---------------------------------------------
// Structures
// ---------------------------------------------

const (
	maxSilentScanHosts = 4096
	scanWorkerCount    = 64
)

type ScanRequest struct {
	StartIP string `json:"start_ip"`
	EndIP   string `json:"end_ip"`
	CIDR    string `json:"cidr"`
}

type ScanDevice struct {
	IP                 string       `json:"ip"`
	MAC                string       `json:"mac"`
	Type               string       `json:"type"`
	Vendor             string       `json:"vendor,omitempty"`
	Family             string       `json:"family,omitempty"`
	Model              string       `json:"model,omitempty"`
	Firmware           string       `json:"firmware,omitempty"`
	Confidence         int          `json:"confidence"`
	Trusted            bool         `json:"trusted"`
	Sources            []string     `json:"sources,omitempty"`
	Evidence           []FPEvidence `json:"evidence,omitempty"`
	Services           []FPService  `json:"services,omitempty"`
	FingerprintVersion int          `json:"fingerprint_version"`
}

// ---------------------------------------------
// ARP Lookup — Linux
// ---------------------------------------------

func lookupMACLinux(ip string) string {
	data, err := os.ReadFile("/proc/net/arp")
	if err != nil {
		return ""
	}

	lines := strings.Split(string(data), "\n")
	for _, line := range lines[1:] {
		fields := strings.Fields(line)
		if len(fields) >= 4 && fields[0] == ip {
			return fields[3]
		}
	}
	return ""
}

// ---------------------------------------------
// ARP Lookup — Windows
// ---------------------------------------------

func lookupMACWindows(ip string) string {
	out, err := exec.Command("arp", "-a", ip).CombinedOutput()
	if err != nil {
		return ""
	}

	lines := strings.Split(string(out), "\n")
	for _, line := range lines {
		fields := strings.Fields(line)
		if len(fields) >= 2 && fields[0] == ip {
			raw := strings.TrimSpace(fields[1])

			// ✅ Canonicalize to "aa:bb:cc:dd:ee:ff" when possible.
			if hw, err := net.ParseMAC(raw); err == nil {
				return hw.String()
			}

			cleaned := strings.ToLower(strings.ReplaceAll(raw, "-", ":"))
			if hw, err := net.ParseMAC(cleaned); err == nil {
				return hw.String()
			}

			// Fallback (should be rare): return cleaned value.
			return cleaned
		}
	}
	return ""
}

// ---------------------------------------------
// Universal MAC lookup
// ---------------------------------------------

func lookupMAC(ip string) string {
	if runtime.GOOS == "windows" {
		return lookupMACWindows(ip)
	}
	return lookupMACLinux(ip)
}

// ---------------------------------------------
// IP Helpers
// ---------------------------------------------

func ipToUint32(ip net.IP) uint32 {
	return binary.BigEndian.Uint32(ip.To4())
}

func uint32ToIP(n uint32) net.IP {
	ip := make(net.IP, 4)
	binary.BigEndian.PutUint32(ip, n)
	return ip
}

// Expand from startIP → endIP (inclusive)
func expandRange(startIP, endIP string) ([]string, error) {
	start := net.ParseIP(startIP).To4()
	end := net.ParseIP(endIP).To4()
	if start == nil || end == nil {
		return nil, errors.New("invalid IP range")
	}

	s := ipToUint32(start)
	e := ipToUint32(end)
	if e < s {
		return nil, errors.New("end < start")
	}

	count := uint64(e) - uint64(s) + 1
	if count > maxSilentScanHosts {
		return nil, fmt.Errorf("scan target limit exceeded: %d hosts (max %d)", count, maxSilentScanHosts)
	}
	ips := make([]string, 0, int(count))
	for i := uint64(s); i <= uint64(e); i++ {
		ips = append(ips, uint32ToIP(uint32(i)).String())
	}
	return ips, nil
}

func expandCIDR(cidr string) ([]string, error) {
	_, network, err := net.ParseCIDR(cidr)
	if err != nil {
		return nil, err
	}
	base := network.IP.To4()
	ones, bits := network.Mask.Size()
	if base == nil || bits != 32 || ones < 0 {
		return nil, errors.New("invalid IPv4 CIDR")
	}

	total := uint64(1) << uint(32-ones)
	startOffset := uint64(0)
	endOffset := total - 1
	usable := total
	// Preserve the previous behavior: skip network+broadcast only when the
	// subnet has more than two addresses. /31 and /32 remain explicitly usable.
	if total > 2 {
		startOffset = 1
		endOffset = total - 2
		usable = total - 2
	}
	if usable > maxSilentScanHosts {
		return nil, fmt.Errorf("scan target limit exceeded: %d hosts (max %d); choose a smaller CIDR/range", usable, maxSilentScanHosts)
	}

	start := uint64(ipToUint32(base.Mask(network.Mask)))
	ips := make([]string, 0, int(usable))
	for off := startOffset; off <= endOffset; off++ {
		ips = append(ips, uint32ToIP(uint32(start+off)).String())
	}
	return ips, nil
}

func inc(ip net.IP) {
	for j := len(ip) - 1; j >= 0; j-- {
		ip[j]++
		if ip[j] != 0 {
			break
		}
	}
}

// ---------------------------------------------
// MAIN SCAN FUNCTION
// ---------------------------------------------

func Scan(req ScanRequest) ([]ScanDevice, error) {

	var ips []string
	var err error

	// Determine scan range
	if req.CIDR != "" {
		ips, err = expandCIDR(req.CIDR)
	} else if req.StartIP != "" && req.EndIP != "" {
		ips, err = expandRange(req.StartIP, req.EndIP)
	} else {
		return nil, errors.New("invalid request")
	}

	if err != nil {
		return nil, err
	}

	// Load trusted list
	trustedList, _ := trusted.GetAll()
	trustedIPs := make(map[string]bool)
	trustedMACs := make(map[string]bool)
	for _, t := range trustedList {
		if ip := strings.TrimSpace(t.IPv4); ip != "" {
			trustedIPs[ip] = true
		}
		if hw, err := net.ParseMAC(strings.TrimSpace(t.MAC)); err == nil {
			trustedMACs[strings.ToLower(hw.String())] = true
		}
	}

	// Bounded worker pool. The previous goroutine-per-IP pattern could create
	// tens of thousands/millions of goroutines before its semaphore applied.
	var wg sync.WaitGroup
	mu := sync.Mutex{}
	results := make([]ScanDevice, 0, len(ips))
	jobs := make(chan string)
	workers := scanWorkerCount
	if len(ips) < workers {
		workers = len(ips)
	}

	scanOne := func(ip string) {
		// Warm-up ARP cache (best-effort).
		if runtime.GOOS == "windows" {
			_ = exec.Command("ping", "-n", "1", "-w", "200", ip).Run()
		} else {
			_ = exec.Command("ping", "-c", "1", "-W", "1", ip).Run()
		}

		mac := lookupMAC(ip)
		if strings.TrimSpace(mac) == "" {
			time.Sleep(50 * time.Millisecond)
			mac = lookupMAC(ip)
			if strings.TrimSpace(mac) == "" {
				return
			}
		}

		fp := DetectFingerprintV2(ip, mac)
		sourceSet := map[string]bool{"arp": true}
		for _, e := range fp.Evidence {
			if e.Source != "" {
				sourceSet[e.Source] = true
			}
		}
		for _, svc := range fp.Services {
			if svc.Protocol != "" {
				sourceSet[svc.Protocol] = true
			}
		}
		sources := make([]string, 0, len(sourceSet))
		for source := range sourceSet {
			sources = append(sources, source)
		}
		sort.Strings(sources)

		canonicalMAC := strings.ToLower(mac)
		if hw, err := net.ParseMAC(mac); err == nil {
			canonicalMAC = strings.ToLower(hw.String())
		}

		dev := ScanDevice{
			IP: ip, MAC: mac, Type: fp.Type, Vendor: fp.Vendor, Family: fp.Family,
			Model: fp.Model, Firmware: fp.Firmware, Confidence: fp.Confidence,
			Trusted: trustedIPs[ip] || trustedMACs[canonicalMAC], Sources: sources,
			Evidence: fp.Evidence, Services: fp.Services, FingerprintVersion: 2,
		}
		maintenance.Emit(maintenance.Observation{MAC: dev.MAC, IP: dev.IP, Protocol: "ARP_SCAN", Name: dev.Model})
		mu.Lock()
		results = append(results, dev)
		mu.Unlock()
	}

	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for ip := range jobs {
				scanOne(ip)
			}
		}()
	}
	for _, ip := range ips {
		jobs <- ip
	}
	close(jobs)
	wg.Wait()
	sort.Slice(results, func(i, j int) bool {
		a := net.ParseIP(results[i].IP).To4()
		b := net.ParseIP(results[j].IP).To4()
		if a == nil || b == nil {
			return results[i].IP < results[j].IP
		}
		return ipToUint32(a) < ipToUint32(b)
	})
	return results, nil
}
