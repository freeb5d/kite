//go:build windows

package system

import (
	"os"
	"path/filepath"
	"sort"
	"strings"
	"unsafe"

	"golang.org/x/sys/windows"
)

// RunningApps lists the program names (like "chrome.exe") of running
// processes, without Windows' own and Kite.
func RunningApps() []string {
	apps := []string{}
	snap, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		return apps
	}
	defer windows.CloseHandle(snap)

	winDir := strings.ToLower(os.Getenv("SystemRoot")) + `\`
	self, _ := os.Executable()
	seen := map[string]bool{strings.ToLower(filepath.Base(self)): true}
	entry := windows.ProcessEntry32{}
	entry.Size = uint32(unsafe.Sizeof(entry))
	for err = windows.Process32First(snap, &entry); err == nil; err = windows.Process32Next(snap, &entry) {
		name := windows.UTF16ToString(entry.ExeFile[:])
		key := strings.ToLower(name)
		if seen[key] {
			continue
		}
		path := processPath(entry.ProcessID)
		if path == "" || strings.HasPrefix(strings.ToLower(path), winDir) {
			continue
		}
		seen[key] = true
		apps = append(apps, name)
	}
	sort.Slice(apps, func(i, j int) bool { return strings.ToLower(apps[i]) < strings.ToLower(apps[j]) })
	return apps
}

func processPath(pid uint32) string {
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, pid)
	if err != nil {
		return ""
	}
	defer windows.CloseHandle(h)
	buf := make([]uint16, windows.MAX_LONG_PATH)
	size := uint32(len(buf))
	if windows.QueryFullProcessImageName(h, 0, &buf[0], &size) != nil {
		return ""
	}
	return windows.UTF16ToString(buf[:size])
}
