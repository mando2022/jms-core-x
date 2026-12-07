package maintenance

import (
	"encoding/json"
	"errors"
	"net"
	"regexp"
	"sort"
	"strings"
)

// All commands are fixed server operations. No reboot, network reload, reset or
// flash write is part of this profile.
const ProbeCommand = `set -e
printf 'COREX_BOARD_BEGIN\n'
ubus call system board
printf '\nCOREX_BOARD_END\nCOREX_NETWORK_BEGIN\n'
uci -q show network
printf 'COREX_NETWORK_END\nCOREX_CHANGES_BEGIN\n'
uci changes network
printf 'COREX_CHANGES_END\nCOREX_HASH_BEGIN\n'
uci export network | sha256sum
printf 'COREX_HASH_END\nCOREX_LINK_BEGIN\n'
ip link show dev br-lan
printf 'COREX_LINK_END\n'`

type Probe struct {
	G500               *G500Profile    `json:"g500_config,omitempty"`
	Board              string          `json:"board"`
	Distribution       string          `json:"distribution"`
	Model              string          `json:"model"`
	Version            string          `json:"version"`
	Target             string          `json:"target"`
	Section            string          `json:"bridge_section"`
	SectionType        string          `json:"bridge_section_type"`
	ConfiguredMAC      string          `json:"configured_mac"`
	RuntimeMAC         string          `json:"runtime_mac"`
	NetworkHash        string          `json:"network_hash"`
	SoftwareEligible   bool            `json:"software_eligible"`
	Reason             string          `json:"reason"`
	IPs                []string        `json:"ips,omitempty"`
	InterfaceMACs      []string        `json:"interface_macs,omitempty"`
	WiFiMACs           []string        `json:"wifi_macs,omitempty"`
	Factory            *FactoryProfile `json:"factory,omitempty"`
	FactoryHash        string          `json:"factory_sha256,omitempty"`
	FactoryBase        string          `json:"factory_base_mac,omitempty"`
	FactoryWAN         string          `json:"factory_wan_mac,omitempty"`
	PermanentEligible  bool            `json:"permanent_eligible"`
	PermanentReason    string          `json:"permanent_reason,omitempty"`
	CandidateMAC       string          `json:"candidate_mac,omitempty"`
	CaseID             string          `json:"case_id,omitempty"`
	CaseEvidenceReason string          `json:"case_evidence_reason,omitempty"`
}

func block(output, begin, end string) (string, error) {
	parts := strings.Split(output, begin+"\n")
	if len(parts) != 2 {
		return "", errors.New("invalid probe markers")
	}
	endparts := strings.Split(parts[1], end)
	if len(endparts) != 2 {
		return "", errors.New("invalid probe markers")
	}
	return strings.TrimSpace(endparts[0]), nil
}

var sectionPattern = regexp.MustCompile(`^network\.(?:[A-Za-z0-9_]+|@device\[[0-9]+\])$`)
var hashPattern = regexp.MustCompile(`^[a-f0-9]{64}$`)
var linkPattern = regexp.MustCompile(`link/ether\s+([0-9a-fA-F:]{17})`)

func ParseProbe(output string) (Probe, error) {
	var p Probe
	raw, err := block(output, "COREX_BOARD_BEGIN", "COREX_BOARD_END")
	if err != nil {
		return p, err
	}
	var b struct {
		Board   string `json:"board_name"`
		Model   string `json:"model"`
		Release struct {
			Distribution string `json:"distribution"`
			Version      string `json:"version"`
			Target       string `json:"target"`
		} `json:"release"`
	}
	if err = json.Unmarshal([]byte(raw), &b); err != nil {
		return p, errors.New("invalid OpenWrt system board response")
	}
	p.Board = b.Board
	p.Distribution = b.Release.Distribution
	p.Model = b.Model
	p.Version = b.Release.Version
	p.Target = b.Release.Target
	network, err := block(output, "COREX_NETWORK_BEGIN", "COREX_NETWORK_END")
	if err != nil {
		return p, err
	}
	values := map[string]string{}
	bridges := []string{}
	for _, line := range strings.Split(network, "\n") {
		key, value, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		values[key] = strings.Trim(value, "'")
	}
	for key, value := range values {
		if strings.HasSuffix(key, ".name") && value == "br-lan" {
			sec := strings.TrimSuffix(key, ".name")
			if values[sec] == "device" && values[sec+".type"] == "bridge" {
				bridges = append(bridges, sec)
			}
		}
	}
	if len(bridges) == 1 && sectionPattern.MatchString(bridges[0]) {
		p.Section = bridges[0]
		p.SectionType = "device"
		p.ConfiguredMAC = MAC(values[p.Section+".macaddr"])
	} else if len(bridges) == 0 && values["network.lan"] == "interface" && values["network.lan.type"] == "bridge" && values["network.lan.ifname"] != "" && values["network.lan.device"] == "" {
		p.Section = "network.lan"
		p.SectionType = "interface"
		p.ConfiguredMAC = MAC(values["network.lan.macaddr"])
	}
	hash, err := block(output, "COREX_HASH_BEGIN", "COREX_HASH_END")
	if err != nil {
		return p, err
	}
	fields := strings.Fields(hash)
	if len(fields) == 0 || !hashPattern.MatchString(fields[0]) {
		return p, errors.New("network hash unavailable")
	}
	p.NetworkHash = fields[0]
	link, err := block(output, "COREX_LINK_BEGIN", "COREX_LINK_END")
	if err != nil {
		return p, err
	}
	matches := linkPattern.FindStringSubmatch(link)
	if len(matches) == 2 {
		p.RuntimeMAC = MAC(matches[1])
	}
	p.Reason = "This operation requires live OpenWrt data and a unique br-lan UCI bridge."
	changes, err := block(output, "COREX_CHANGES_BEGIN", "COREX_CHANGES_END")
	if err != nil {
		return p, err
	}
	if b.Release.Distribution == "OpenWrt" && p.Board != "" && p.Version != "" && p.Target != "" {
		p.Reason = "A unique br-lan UCI bridge and runtime Ethernet MAC are required."
		if p.Section != "" && ValidWriteMAC(p.RuntimeMAC) {
			p.SoftwareEligible = true
			p.Reason = "Save the Managed MAC on br-lan until factory reset after the selected maintenance session. Eligibility follows the live OpenWrt configuration, independent of model name. Runtime is unchanged until a separately scheduled reboot; flash is never written."
		}
	}
	if changes != "" {
		p.SoftwareEligible = false
		p.Reason = "Uncommitted network changes exist on the device. Resolve them before a new diagnostic; maintenance will not commit another administrator's edits."
	}
	return p, nil
}

// Compare canonical sets, not interface order. A session without Wi-Fi evidence
// cannot authorize a write, including sessions produced by previous revisions.
func SameWiFiIdentity(current, verified []string) bool {
	canonical := func(values []string) []string {
		seen := map[string]bool{}
		for _, value := range values {
			if mac := MAC(value); ValidWriteMAC(mac) {
				seen[mac] = true
			}
		}
		out := make([]string, 0, len(seen))
		for mac := range seen {
			out = append(out, mac)
		}
		sort.Strings(out)
		return out
	}
	a, b := canonical(current), canonical(verified)
	return len(a) > 0 && strings.Join(a, ",") == strings.Join(b, ",")
}

// Recheck the same observed Wi-Fi identity inside the write command itself.
// No interface names or remote text are interpolated into shell code.
func WiFiWriteGuard(p Probe) (string, error) {
	if !SameWiFiIdentity(p.WiFiMACs, p.WiFiMACs) {
		return "", errors.New("verified Wi-Fi identity required")
	}
	seen := map[string]bool{}
	for _, value := range p.WiFiMACs {
		mac := MAC(value)
		if !ValidWriteMAC(mac) {
			return "", errors.New("invalid Wi-Fi identity")
		}
		seen[mac] = true
	}
	macs := make([]string, 0, len(seen))
	for mac := range seen {
		macs = append(macs, mac)
	}
	sort.Strings(macs)
	return `set -e
corex_wifi_canonical() {
 tr 'A-Z' 'a-z' | grep -E '^[0-9a-f][02468ace](:[0-9a-f]{2}){5}$' | grep -v '^00:00:00:00:00:00$' | sort -u
}
WIFI=$(for radio in /sys/class/ieee80211/*; do
 if test -r "$radio/macaddress"; then cat "$radio/macaddress"; fi
done | corex_wifi_canonical)
if test -z "$WIFI"; then
 WIFI=$(for iface in /sys/class/net/*; do
  if test -d "$iface/wireless" || test -e "$iface/phy80211"; then
   if test -r "$iface/address"; then cat "$iface/address"; fi
  fi
 done | corex_wifi_canonical)
fi
test "$WIFI" = '` + strings.Join(macs, "\n") + "'\n", nil
}

func SoftwareCommand(p Probe, mac string) (string, error) {
	if !p.SoftwareEligible || !sectionPattern.MatchString(p.Section) || !hashPattern.MatchString(p.NetworkHash) || !ValidWriteMAC(mac) {
		return "", errors.New("unvalidated software plan")
	}
	hw, _ := net.ParseMAC(mac)
	mac = strings.ToLower(hw.String())
	bridgeGuard := "test \"$(uci -q get '" + p.Section + ".name')\" = 'br-lan'\n" +
		"test \"$(uci -q get '" + p.Section + ".type')\" = 'bridge'\n"
	if p.SectionType == "interface" {
		if p.Section != "network.lan" {
			return "", errors.New("unvalidated legacy LAN bridge")
		}
		bridgeGuard = "test \"$(uci -q get 'network.lan')\" = 'interface'\n" +
			"test \"$(uci -q get 'network.lan.type')\" = 'bridge'\n"
	} else if p.SectionType != "device" {
		return "", errors.New("unvalidated bridge schema")
	}
	// Compare export hash again on the device immediately before commit. A local
	// administrator editing network config invalidates the plan as well.
	return "set -e\n" +
		"test -z \"$(uci changes network)\"\n" +
		"test \"$(uci export network | sha256sum | cut -d' ' -f1)\" = '" + p.NetworkHash + "'\n" +
		bridgeGuard +
		"uci set '" + p.Section + ".macaddr=" + mac + "'\nuci commit network\n" +
		"test \"$(uci -q get '" + p.Section + ".macaddr')\" = '" + mac + "'\n" +
		"printf 'COREX_CONFIGURED_OK\\n'\n", nil
}
