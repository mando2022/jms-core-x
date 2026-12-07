//go:build windows

package licensing

import (
	"bytes"
	"fmt"
	"os/exec"
	"strings"
)

const licenseRegistryKey = `HKLM\SOFTWARE\JMS\Core-X\Licensing`

func writeRegistryMirror(values map[string]string) error {
	for name, value := range values {
		if strings.TrimSpace(name) == "" {
			continue
		}
		cmd := exec.Command("reg.exe", "ADD", licenseRegistryKey, "/v", name, "/t", "REG_SZ", "/d", value, "/f")
		if out, err := cmd.CombinedOutput(); err != nil {
			return fmt.Errorf("registry mirror %s: %w: %s", name, err, strings.TrimSpace(string(out)))
		}
	}
	return nil
}

func readRegistryMirror(names ...string) (map[string]string, bool, error) {
	out := make(map[string]string)
	for _, name := range names {
		cmd := exec.Command("reg.exe", "QUERY", licenseRegistryKey, "/v", name)
		b, err := cmd.CombinedOutput()
		if err != nil {
			text := strings.ToLower(string(b))
			if strings.Contains(text, "unable to find") || strings.Contains(text, "not found") || strings.Contains(text, "cannot find") {
				return out, false, nil
			}
			return out, false, fmt.Errorf("registry query %s: %w", name, err)
		}
		lines := bytes.Split(b, []byte{'\n'})
		found := false
		for _, line := range lines {
			fields := strings.Fields(string(line))
			if len(fields) >= 3 && strings.EqualFold(fields[0], name) && strings.EqualFold(fields[1], "REG_SZ") {
				out[name] = strings.Join(fields[2:], " ")
				found = true
				break
			}
		}
		if !found {
			return out, false, nil
		}
	}
	return out, true, nil
}
