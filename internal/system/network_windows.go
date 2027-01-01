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

// PhysicalDNS lists the IPv4 DNS servers of the adapter that reaches the
// internet. Loopback ones are left out: a resolver on this computer would
// send its own queries into the tunnel.
func PhysicalDNS() []string {
	index, _, err := defaultRoute()
	if err != nil {
		return nil
	}
	size := uint32(16 << 10)
	var buf []byte
	for i := 0; i < 3; i++ {
		buf = make([]byte, size)
		err = windows.GetAdaptersAddresses(windows.AF_INET, windows.GAA_FLAG_SKIP_ANYCAST|windows.GAA_FLAG_SKIP_MULTICAST, 0,
			(*windows.IpAdapterAddresses)(unsafe.Pointer(&buf[0])), &size)
		if err != windows.ERROR_BUFFER_OVERFLOW {
			break
		}
	}
	if err != nil {
		return nil
	}
	var servers []string
	for a := (*windows.IpAdapterAddresses)(unsafe.Pointer(&buf[0])); a != nil; a = a.Next {
		if a.IfIndex != index {
			continue
		}
		for d := a.FirstDnsServerAddress; d != nil; d = d.Next {
			if ip := d.Address.IP().To4(); ip != nil && !ip.IsLoopback() {
				servers = append(servers, ip.String())
			}
		}
	}
	return servers
}
