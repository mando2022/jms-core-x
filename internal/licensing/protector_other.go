//go:build !windows

package licensing

func protectMachine(data []byte) ([]byte, error)   { return append([]byte(nil), data...), nil }
func unprotectMachine(data []byte) ([]byte, error) { return append([]byte(nil), data...), nil }
