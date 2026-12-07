package maintenance

import (
	"bytes"
	"errors"
	"fmt"
	"net"
	"strings"
)

const G500ConfigSize = 524288
const G500BaseOffset = 0x40004

// This replacement profile is independent of blank-factory repair.
// Board and all supplied partition boundaries must match before any write.
type G500Profile struct {
	LayoutHash string   `json:"layout_sha256"`
	BeforeHash string   `json:"config_before_sha256,omitempty"`
	AfterHash  string   `json:"config_after_sha256,omitempty"`
	BaseMAC    string   `json:"base_mac,omitempty"`
	Addresses  []string `json:"derived_macs,omitempty"`
}

const G500LayoutCommand = `set -eu
printf 'COREX_G500_MTD_BEGIN\n'
cat /proc/mtd
printf 'COREX_G500_MTD_END\nCOREX_G500_HASH_BEGIN\n'
sha256sum /proc/mtd
printf 'COREX_G500_HASH_END\n'
test "$(cat /tmp/sysinfo/board_name)" = 'mercury,mc-g500'
test "$(cat /sys/class/mtd/mtd1/name)" = 'Config'
test "$(cat /sys/class/mtd/mtd1/size)" = '524288'
test "$(cat /sys/class/mtd/mtd1/erasesize)" = '131072'
if test -r /sys/class/mtd/mtd1/bad_blocks; then test "$(cat /sys/class/mtd/mtd1/bad_blocks)" = '0'; fi
`

func ParseG500Layout(p Probe, output string) (*G500Profile, error) {
	if p.Board != "mercury,mc-g500" || p.Distribution != "OpenWrt" || !p.SoftwareEligible {
		return nil, errors.New("G500 Config replacement requires the live mercury,mc-g500 OpenWrt board")
	}
	raw, err := block(output, "COREX_G500_MTD_BEGIN", "COREX_G500_MTD_END")
	if err != nil {
		return nil, err
	}
	expected := []string{
		`dev: size erasesize name`,
		`mtd0: 00080000 00020000 "Bootloader"`,
		`mtd1: 00080000 00020000 "Config"`,
		`mtd2: 00040000 00020000 "Factory"`,
		`mtd3: 03000000 00020000 "firmware"`,
		`mtd4: 00400000 00020000 "kernel"`,
		`mtd5: 02c00000 00020000 "rootfs"`,
		`mtd6: 02760000 00020000 "rootfs_data"`,
		`mtd7: 03000000 00020000 "firmware2"`,
		`mtd8: 00800000 00020000 "Rootfs"`,
		`mtd9: 01600000 00020000 "userdata"`,
	}
	lines := strings.Split(raw, "\n")
	if len(lines) != len(expected) {
		return nil, errors.New("G500 partition layout differs from the tested Config profile")
	}
	for i, line := range lines {
		if strings.Join(strings.Fields(line), " ") != expected[i] {
			return nil, errors.New("G500 partition layout differs from the tested Config profile")
		}
	}
	rawHash, err := block(output, "COREX_G500_HASH_BEGIN", "COREX_G500_HASH_END")
	if err != nil {
		return nil, err
	}
	f := strings.Fields(rawHash)
	if len(f) != 2 || !hashPattern.MatchString(f[0]) || f[1] != "/proc/mtd" {
		return nil, errors.New("G500 partition hash unavailable")
	}
	return &G500Profile{LayoutHash: f[0]}, nil
}

func ReplacementAddresses(operation, mac string) ([]string, error) {
	mac = MAC(mac)
	if !ValidWriteMAC(mac) {
		return nil, errors.New("enter a valid six-byte unicast MAC; zero, broadcast and multicast addresses are rejected")
	}
	count := 1
	if operation == "replace_factory_mac" {
		count = 2
	}
	if operation == "replace_g500_base_mac" {
		count = 5
	}
	out := []string{mac}
	for len(out) < count {
		next, e := NextMAC(out[len(out)-1])
		if e != nil {
			return nil, e
		}
		out = append(out, next)
	}
	return out, nil
}

func PatchG500Config(p Probe, original []byte, mac string) ([]byte, error) {
	if p.Board != "mercury,mc-g500" || p.Distribution != "OpenWrt" || p.G500 == nil || !hashPattern.MatchString(p.G500.LayoutHash) || len(original) != G500ConfigSize {
		return nil, errors.New("unvalidated G500 Config image/layout")
	}
	addresses, err := ReplacementAddresses("replace_g500_base_mac", mac)
	if err != nil {
		return nil, err
	}
	hw, _ := net.ParseMAC(addresses[0])
	patched := append([]byte{}, original...)
	copy(patched[G500BaseOffset:G500BaseOffset+6], hw)
	if !bytes.Equal(original[:G500BaseOffset], patched[:G500BaseOffset]) || !bytes.Equal(original[G500BaseOffset+6:], patched[G500BaseOffset+6:]) {
		return nil, errors.New("G500 patch exceeded the six Base-MAC bytes")
	}
	return patched, nil
}

func G500WriteCommand(p Probe, beforeHash, afterHash, suffix string) (string, error) {
	if p.Board != "mercury,mc-g500" || p.G500 == nil || !hashPattern.MatchString(p.G500.LayoutHash) || !hashPattern.MatchString(beforeHash) || !hashPattern.MatchString(afterHash) || !hashPattern.MatchString(suffix) || !hashPattern.MatchString(p.NetworkHash) {
		return "", errors.New("unvalidated G500 Config write plan")
	}
	return fmt.Sprintf(`set -eu
umask 077
D=/tmp/corex-g500-%s
mkdir "$D"
cat > "$D/after.bin"
test "$(wc -c < "$D/after.bin" | tr -d '[:space:]')" = '524288'
test "$(sha256sum "$D/after.bin" | cut -d' ' -f1)" = '%s'
test "$(cat /tmp/sysinfo/board_name)" = 'mercury,mc-g500'
test "$(sha256sum /proc/mtd | cut -d' ' -f1)" = '%s'
test "$(cat /sys/class/mtd/mtd1/name)" = 'Config'
test "$(cat /sys/class/mtd/mtd1/size)" = '524288'
test "$(cat /sys/class/mtd/mtd1/erasesize)" = '131072'
if test -r /sys/class/mtd/mtd1/bad_blocks; then test "$(cat /sys/class/mtd/mtd1/bad_blocks)" = '0'; fi
test -z "$(uci changes network)"
test "$(uci export network | sha256sum | cut -d' ' -f1)" = '%s'
test "$(sha256sum /dev/mtd1ro | cut -d' ' -f1)" = '%s'
cat /dev/mtd1ro > "$D/before.bin"
test "$(sha256sum "$D/before.bin" | cut -d' ' -f1)" = '%s'
/sbin/mtd -q -q write "$D/after.bin" Config > "$D/writer.log" 2>&1
sync
test "$(sha256sum /dev/mtd1ro | cut -d' ' -f1)" = '%s'
printf 'COREX_G500_CONFIG_SAVED_OK\n'
`, suffix, afterHash, p.G500.LayoutHash, p.NetworkHash, beforeHash, beforeHash, afterHash), nil
}

// Executed only after a durable checkpoint and independent full read-back.
// The acknowledgement verifies reset command success and reboot scheduling,
// not a completed physical restart. No automatic retry is allowed.
const G500ResetCommand = `set -eu
test "$(cat /tmp/sysinfo/board_name)" = 'mercury,mc-g500'
sync
firstboot -y
sync
(sleep 2; reboot) >/dev/null 2>&1 </dev/null &
printf 'COREX_G500_RESET_REBOOT_REQUESTED\n'
`
