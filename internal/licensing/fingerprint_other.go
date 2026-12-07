//go:build !windows

package licensing

import (
	"os"
	"runtime"
)

func collectHostFacts() (map[string]string, error) {
	// Non-Windows builds exist for CI and developer validation. Production
	// licensing is Windows-targeted; this fallback avoids coupling Linux tests to
	// Windows CIM while still providing a deterministic per-host development ID.
	host, _ := os.Hostname()
	return map[string]string{
		"system_uuid": runtime.GOOS + ":" + runtime.GOARCH + ":" + host,
	}, nil
}
