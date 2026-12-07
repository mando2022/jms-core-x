//go:build !windows

package licensing

import "errors"

func writeRegistryMirror(values map[string]string) error {
	return errors.New("Windows registry mirror is unavailable on this platform")
}
func readRegistryMirror(names ...string) (map[string]string, bool, error) {
	return map[string]string{}, false, nil
}
