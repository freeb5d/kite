//go:build windows

package system

import "testing"

func TestPhysicalInterface(t *testing.T) {
	name, err := PhysicalInterface()
	if err != nil || name == "" {
		t.Fatalf("PhysicalInterface() = %q, %v", name, err)
	}
	if id := NetworkID(); id == "" || id != NetworkID() {
		t.Fatalf("NetworkID() = %q, want a stable non-empty value", id)
	}
	t.Logf("%s %s", name, NetworkID())
}

func TestPhysicalDNSAndRunningApps(t *testing.T) {
	if dns := PhysicalDNS(); len(dns) == 0 {
		t.Fatal("no DNS server found")
	} else {
		t.Log(dns)
	}
	if apps := RunningApps(); len(apps) == 0 {
		t.Fatal("no running apps found")
	} else {
		t.Log(apps)
	}
}
