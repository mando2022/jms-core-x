//go:build windows

package licensing

import (
	"context"
	"encoding/json"
	"fmt"
	"os/exec"
	"strings"
	"time"

	"golang.org/x/sys/windows/registry"
)

func collectHostFacts() (map[string]string, error) {
	const script = `$ErrorActionPreference='SilentlyContinue'; $c=Get-CimInstance Win32_ComputerSystemProduct; $b=Get-CimInstance Win32_BaseBoard | Select-Object -First 1; $bios=Get-CimInstance Win32_BIOS | Select-Object -First 1; $disks=@(Get-CimInstance Win32_DiskDrive | ForEach-Object { $_.SerialNumber } | Where-Object { $_ } | Sort-Object -Unique); [ordered]@{system_uuid=[string]$c.UUID;baseboard_serial=[string]$b.SerialNumber;bios_serial=[string]$bios.SerialNumber;disk_serials=($disks -join '|')} | ConvertTo-Json -Compress`
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	out, commandErr := exec.CommandContext(ctx, "powershell.exe", "-NoProfile", "-NonInteractive", "-Command", script).Output()
	m := map[string]string{}
	if commandErr == nil {
		_ = json.Unmarshal(out, &m)
	}
	hasHardware := false
	for k, v := range m {
		m[k] = strings.TrimSpace(v)
		hasHardware = hasHardware || !isPlaceholderHardwareValue(v)
	}
	if hasHardware {
		return m, nil // Do not change an existing hardware-based HostID.
	}
	// Some Windows installations restrict WMI and older emulation does not
	// provide it. Use the existing OS identity only as an explicit fallback.
	// It is hashed by BuildFingerprint; don't mislabel it as hardware proof.
	key, err := registry.OpenKey(registry.LOCAL_MACHINE, `SOFTWARE\Microsoft\Cryptography`, registry.QUERY_VALUE|registry.WOW64_64KEY)
	if err == nil {
		defer key.Close()
		guid, _, readErr := key.GetStringValue("MachineGuid")
		if readErr == nil && !isPlaceholderHardwareValue(guid) {
			return map[string]string{"machine_guid": guid}, nil
		}
	}
	return nil, fmt.Errorf("Windows could not supply a stable hardware or machine identity")
}
