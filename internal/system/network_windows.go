//go:build windows

package system

import (
	"errors"
	"fmt"
	"net"
	"sync"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

var errNoNetwork = errors.New("no network connection")

// defaultRoute returns the interface index and gateway of the best IPv4
// default route. Kite's own adapter never matches: it uses two /1 routes.
func defaultRoute() (index, gateway uint32, err error) {
	var table *windows.MibIpForwardTable2
	if err := windows.GetIpForwardTable2(windows.AF_INET, &table); err != nil {
		return 0, 0, fmt.Errorf("read routes: %w", err)
	}
	defer windows.FreeMibTable(unsafe.Pointer(table))

	best := ^uint64(0)
	for _, r := range table.Rows() {
		if r.DestinationPrefix.PrefixLength != 0 {
			continue
		}
		iface := windows.MibIpInterfaceRow{Family: windows.AF_INET, InterfaceIndex: r.InterfaceIndex}
		if windows.GetIpInterfaceEntry(&iface) != nil || iface.Connected == 0 {
			continue
		}
		if metric := uint64(r.Metric) + uint64(iface.Metric); metric < best {
			best, index, gateway = metric, r.InterfaceIndex, r.NextHop.Data[0]
		}
	}
	if index == 0 {
		return 0, 0, errNoNetwork
	}
	return index, gateway, nil
}

// NetworkID identifies the network the machine is on (adapter + gateway);
// empty while offline.
func NetworkID() string {
	index, gateway, err := defaultRoute()
	if err != nil {
		return ""
	}
	return fmt.Sprintf("%d/%08x", index, gateway)
}

var physical struct {
	sync.Mutex
	at   time.Time
	name string
	err  error
}

// PhysicalInterface names the adapter that really reaches the internet, or
// fails while offline. Cached for a second: it's asked on every dial.
func PhysicalInterface() (string, error) {
	physical.Lock()
	defer physical.Unlock()
	if time.Since(physical.at) < time.Second {
		return physical.name, physical.err
	}
	physical.name = ""
	index, _, err := defaultRoute()
	if err == nil {
		var iface *net.Interface
		if iface, err = net.InterfaceByIndex(int(index)); err == nil {
			physical.name = iface.Name
		}
	}
	physical.err, physical.at = err, time.Now()
	return physical.name, physical.err
}
