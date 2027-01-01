//go:build !windows

package system

import "errors"

// NetworkID is only implemented where TUN mode is (Windows).
func NetworkID() string { return "" }

func PhysicalDNS() []string { return nil }

func PhysicalInterface() (string, error) {
	return "", errors.New("TUN mode is not implemented on this platform yet")
}
