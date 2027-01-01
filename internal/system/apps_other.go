//go:build !windows

package system

// RunningApps is only needed where split tunnelling exists (Windows).
func RunningApps() []string { return []string{} }
