package maintenance

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"regexp"
	"sort"
	"strings"
	"time"
)

const FactorySize = 262144
const FactoryOffset = 0xE000

// Explicit connection test: no device identity or repair probe is run.
const ConnectionCommand = "printf 'COREX_SSH_CONNECTED\\n'"

// This exact layout comes from the supplied live-device transcripts.
// This is a data-area repair profile, not an arbitrary MAC replacement tool.
type FactoryProfile struct {
	Name    string `json:"name"`
	Type    string `json:"type"`
	Size    string `json:"size"`
	Erase   string `json:"erase"`
	Write   string `json:"write"`
	OOB     string `json:"oob"`
	Bad     string `json:"bad"`
	Flags   string `json:"flags,omitempty"`
	Mapping string `json:"mapping"`
}

const VerificationCommand = ProbeCommand + `
printf 'COREX_ADDR_BEGIN\n'
ip -4 addr show
printf 'COREX_ADDR_END\nCOREX_MACS_BEGIN\n'
ip link show
printf 'COREX_MACS_END\nCOREX_WIFI_RADIOS_BEGIN\n'
for radio in /sys/class/ieee80211/*; do
 if test -r "$radio/macaddress"; then cat "$radio/macaddress"; fi
done
printf 'COREX_WIFI_RADIOS_END\nCOREX_WIFI_INTERFACES_BEGIN\n'
for iface in /sys/class/net/*; do
 if test -d "$iface/wireless" || test -e "$iface/phy80211"; then
  if test -r "$iface/address"; then cat "$iface/address"; fi
 fi
done
printf 'COREX_WIFI_INTERFACES_END\nCOREX_FACTORY_BEGIN\n'
for p in name type size erasesize writesize oobsize bad_blocks flags; do
 printf '%s=' "$p"
 if test -r "/sys/class/mtd/mtd2/$p"; then cat "/sys/class/mtd/mtd2/$p" 2>/dev/null || printf 'unavailable\n'; else printf 'unavailable\n'; fi
done
D=/sys/firmware/devicetree/base
for path in \
 'nand@1e003000/partitions/partition@100000/reg' \
 'nand@1e003000/partitions/partition@100000/macaddr@e000/reg' \
 'nand@1e003000/partitions/partition@100000/macaddr@e000/phandle' \
 'nand@1e003000/partitions/partition@100000/macaddr@e006/reg' \
 'nand@1e003000/partitions/partition@100000/macaddr@e006/phandle' \
 'ethernet@1e100000/mac@0/nvmem-cells' \
 'ethernet@1e100000/mdio-bus/switch@1f/ports/port@0/nvmem-cells' \
 'ethernet@1e100000/mdio-bus/switch@1f/ports/port@0/label'; do
 printf '%s=' "$path"
 if test -r "$D/$path" && command -v hexdump >/dev/null 2>&1; then hexdump -v -e '1/1 "%02x"' "$D/$path" 2>/dev/null || printf 'unavailable'; else printf 'unavailable'; fi
 printf '\n'
done
printf 'COREX_FACTORY_END\n'`

const expectedMapping = "0010000000040000|0000e00000000006|00000012|0000e00600000006|00000013|00000012|00000013|77616e00"

func ImageHash(image []byte) string { sum := sha256.Sum256(image); return hex.EncodeToString(sum[:]) }

func ParseVerification(output, expectedIP string) (Probe, error) {
	return parseEndpoint(output, expectedIP, true)
}

func ParseManualEndpoint(output, expectedIP string) (Probe, error) {
	return parseEndpoint(output, expectedIP, false)
}

func parseEndpoint(output, expectedIP string, requireWiFi bool) (Probe, error) {
	p, err := ParseProbe(output)
	if err != nil {
		return p, err
	}
	addresses, err := block(output, "COREX_ADDR_BEGIN", "COREX_ADDR_END")
	if err != nil {
		return p, err
	}
	for _, line := range strings.Split(addresses, "\n") {
		fields := strings.Fields(line)
		if len(fields) > 1 && fields[0] == "inet" {
			ip, _, e := net.ParseCIDR(fields[1])
			if e == nil {
				p.IPs = append(p.IPs, ip.String())
			}
		}
	}
	match := false
	for _, ip := range p.IPs {
		if ip == expectedIP {
			match = true
		}
	}
	if !match {
		return p, errors.New("SSH endpoint does not report the selected Managed IP")
	}
	links, err := block(output, "COREX_MACS_BEGIN", "COREX_MACS_END")
	if err != nil {
		return p, err
	}
	for _, match := range linkPattern.FindAllStringSubmatch(links, -1) {
		if mac := MAC(match[1]); ValidWriteMAC(mac) {
			p.InterfaceMACs = append(p.InterfaceMACs, mac)
		}
	}
	factory, err := block(output, "COREX_FACTORY_BEGIN", "COREX_FACTORY_END")
	if err != nil {
		return p, err
	}
	vals := map[string]string{}
	mapping := []string{}
	for _, line := range strings.Split(factory, "\n") {
		key, value, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		vals[key] = value
		if strings.Contains(key, "/") {
			mapping = append(mapping, value)
		}
	}
	p.Factory = &FactoryProfile{Name: vals["name"], Type: vals["type"], Size: vals["size"], Erase: vals["erasesize"], Write: vals["writesize"], OOB: vals["oobsize"], Bad: vals["bad_blocks"], Flags: vals["flags"], Mapping: strings.Join(mapping, "|")}
	radios, err := block(output, "COREX_WIFI_RADIOS_BEGIN", "COREX_WIFI_RADIOS_END")
	if err != nil {
		return p, errors.New("Wi-Fi radio evidence unavailable; verify again with the current verifier")
	}
	interfaces, err := block(output, "COREX_WIFI_INTERFACES_BEGIN", "COREX_WIFI_INTERFACES_END")
	if err != nil {
		return p, errors.New("Wi-Fi interface evidence unavailable")
	}
	// Prefer physical radio addresses; virtual interface MACs can change with
	// SSID/interface configuration. Fall back only when radios expose no MAC.
	collect := func(raw string) []string {
		seen := map[string]bool{}
		for _, value := range strings.Fields(raw) {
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
	p.WiFiMACs = collect(radios)
	if len(p.WiFiMACs) == 0 {
		p.WiFiMACs = collect(interfaces)
	}
	if requireWiFi && len(p.WiFiMACs) == 0 {
		return p, errors.New("No valid Wi-Fi MAC reported by radio or wireless interfaces; no maintenance write authorized")
	}
	p.PermanentReason = "Live flash layout does not match the verified blank-cell repair layout; temporary UCI fixation remains independent"
	return p, nil
}

func FactoryLayoutValid(p Probe) bool {
	f := p.Factory
	return p.SoftwareEligible && p.Distribution == "OpenWrt" && safeBoardName.MatchString(p.Board) && f != nil && f.Name == "factory" && f.Type == "nand" && f.Size == "262144" && f.Erase == "131072" && f.Write == "2048" && f.OOB == "64" && f.Bad == "0" && f.Mapping == expectedMapping
}

var safeBoardName = regexp.MustCompile(`^[A-Za-z0-9,._+-]+$`)

func NextMAC(mac string) (string, error) {
	hw, err := net.ParseMAC(mac)
	if err != nil || !ValidWriteMAC(mac) {
		return "", errors.New("invalid base MAC")
	}
	for i := len(hw) - 1; i >= 0; i-- {
		hw[i]++
		if hw[i] != 0 {
			break
		}
	}
	result := strings.ToLower(hw.String())
	if !ValidWriteMAC(result) || result == MAC(mac) {
		return "", errors.New("invalid WAN MAC")
	}
	return result, nil
}

// Preserves all calibration/factory bytes outside the two observed six-byte cells.
// Healthy cells are not overwritten with an unrelated Managed baseline.
func PatchFactory(p Probe, original []byte, mac string) ([]byte, error) {
	return patchFactory(p, original, mac, false)
}

// Explicit administrator replacement is separate from blank-cell repair.
func ReplaceFactory(p Probe, original []byte, mac string) ([]byte, error) {
	return patchFactory(p, original, mac, true)
}
func patchFactory(p Probe, original []byte, mac string, replace bool) ([]byte, error) {
	if !FactoryLayoutValid(p) || len(original) != FactorySize || (!replace && p.ConfiguredMAC != "" && p.ConfiguredMAC != MAC(mac)) {
		return nil, errors.New("unvalidated factory image/layout")
	}
	wan, err := NextMAC(mac)
	if err != nil {
		return nil, err
	}
	baseHW, _ := net.ParseMAC(mac)
	wanHW, _ := net.ParseMAC(wan)
	cells := append(append([]byte{}, baseHW...), wanHW...)
	old := original[FactoryOffset : FactoryOffset+12]
	blank := bytes.Equal(old, bytes.Repeat([]byte{0xff}, 12))
	if !replace && !blank && !bytes.Equal(old, cells) {
		return nil, errors.New("Factory contains existing MACs different from the Managed baseline; no permanent overwrite authorized")
	}
	patched := append([]byte{}, original...)
	copy(patched[FactoryOffset:FactoryOffset+12], cells)
	return patched, nil
}

func PrepareFactory(p *Probe, image []byte, mac string) error {
	if len(image) != FactorySize {
		return errors.New("incomplete factory image")
	}
	p.FactoryHash = ImageHash(image)
	p.FactoryBase = net.HardwareAddr(image[FactoryOffset : FactoryOffset+6]).String()
	p.FactoryWAN = net.HardwareAddr(image[FactoryOffset+6 : FactoryOffset+12]).String()
	_, err := PatchFactory(*p, image, mac)
	p.PermanentEligible = err == nil
	if err != nil {
		p.PermanentReason = err.Error()
	} else if p.FactoryBase == MAC(mac) {
		p.PermanentReason = "Factory MACs already match; no flash rewrite needed"
	} else {
		p.PermanentReason = "Both factory MAC cells are blank and the live LAN/WAN mapping matches; data-area repair is available regardless of model name"
	}
	return nil
}

func VerificationFresh(completedAt, mac, ip, snapshot, actor string, jobMAC, jobIP, jobSnapshot, jobActor, state, operation, fingerprint string, now time.Time) bool {
	at, err := time.Parse(time.RFC3339Nano, completedAt)
	return err == nil && !at.After(now) && now.Sub(at) < 5*time.Minute && mac == jobMAC && ip == jobIP && snapshot == jobSnapshot && actor == jobActor && state == "succeeded" && (operation == "verify" || operation == "connect") && strings.HasPrefix(fingerprint, "SHA256:")
}

func FactoryWriteCommand(p Probe, beforeHash, afterHash, suffix string) (string, error) {
	if !FactoryLayoutValid(p) || !hashPattern.MatchString(beforeHash) || !hashPattern.MatchString(afterHash) || !hashPattern.MatchString(suffix) {
		return "", errors.New("unvalidated flash write plan")
	}
	// Uses normal ECC-aware MTD access. No -n, force, raw OOB, reboot or reset.
	return fmt.Sprintf(`set -eu
umask 077
D=/tmp/corex-factory-%s
mkdir "$D"
cat > "$D/after.bin"
test "$(wc -c < "$D/after.bin" | tr -d '[:space:]')" = '262144'
test "$(sha256sum "$D/after.bin" | cut -d' ' -f1)" = '%s'
test "$(cat /tmp/sysinfo/board_name)" = '%s'
test "$(cat /sys/class/mtd/mtd2/name)" = 'factory'
test "$(cat /sys/class/mtd/mtd2/type)" = 'nand'
test "$(cat /sys/class/mtd/mtd2/size)" = '262144'
test "$(cat /sys/class/mtd/mtd2/erasesize)" = '131072'
test "$(cat /sys/class/mtd/mtd2/bad_blocks)" = '0'
test "$(sha256sum /dev/mtd2ro | cut -d' ' -f1)" = '%s'
cat /dev/mtd2ro > "$D/before.bin"
test "$(sha256sum "$D/before.bin" | cut -d' ' -f1)" = '%s'
# Load the matching installed module only when this partition is read-only.
OWN_UNLOCK=0
restore_protection() {
 if test "$OWN_UNLOCK" = 1; then
  rmmod mtd_rw || { printf 'COREX_PROTECTION_RESTORE_FAILED\n' >&2; return 1; }
  FLAGS=$(cat /sys/class/mtd/mtd2/flags)
  test "$((FLAGS & 1024))" = 0
  OWN_UNLOCK=0
 fi
}
trap 'restore_protection' EXIT
FLAGS=$(cat /sys/class/mtd/mtd2/flags)
if test "$((FLAGS & 1024))" = 0; then
 MODULE="/lib/modules/$(uname -r)/mtd-rw.ko"
 test -f "$MODULE" || { printf 'COREX_UNLOCK_MODULE_MISSING\n' >&2; exit 1; }
 insmod "$MODULE" i_want_a_brick=1
 OWN_UNLOCK=1
 FLAGS=$(cat /sys/class/mtd/mtd2/flags)
 test "$((FLAGS & 1024))" != 0 || { printf 'COREX_FACTORY_STILL_READ_ONLY\n' >&2; exit 1; }
fi
/sbin/mtd -q -q write "$D/after.bin" /dev/mtd2 > "$D/writer.log" 2>&1
/sbin/mtd verify "$D/after.bin" /dev/mtd2 >> "$D/writer.log" 2>&1
test "$(sha256sum /dev/mtd2ro | cut -d' ' -f1)" = '%s'
restore_protection
trap - EXIT
printf 'COREX_FACTORY_SAVED_OK\n'
`, suffix, afterHash, p.Board, beforeHash, beforeHash, afterHash), nil
}

// Read-only prerequisite check; loading/unloading is done only inside the guarded write.
const FactoryUnlockCheckCommand = `set -eu
FLAGS=$(cat /sys/class/mtd/mtd2/flags)
if test "$((FLAGS & 1024))" != 0; then
 printf 'COREX_FACTORY_WRITABLE\n'
elif test -f "/lib/modules/$(uname -r)/mtd-rw.ko"; then
 printf 'COREX_UNLOCK_MODULE_READY\n'
else
 printf 'COREX_UNLOCK_MODULE_MISSING\n'
fi`
