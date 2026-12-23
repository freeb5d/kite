package xray

import (
	"bytes"
	"errors"
	"fmt"
	"net"
	"strings"
	"sync"
	"time"

	"github.com/xtls/xray-core/core"
	"github.com/xtls/xray-core/features/stats"
	"github.com/xtls/xray-core/infra/conf/serial"

	// Registers every inbound/outbound/proxy protocol implementation via
	// their init() functions -- core.New can't build any of them otherwise.
	_ "github.com/xtls/xray-core/main/distro/all"

	"github.com/freeb5d/kite/internal/system"
	"github.com/freeb5d/kite/pkg/conntrack"
	"github.com/freeb5d/kite/pkg/profile"
	"github.com/freeb5d/kite/pkg/sshbridge"
)

type State string

const (
	StateStopped  State = "stopped"
	StateStarting State = "starting"
	StateRunning  State = "running"
	StateError    State = "error"
)

type Status struct {
	State   State  `json:"state"`
	Server  string `json:"server,omitempty"`
	Mode    Mode   `json:"mode,omitempty"`
	Message string `json:"message,omitempty"`
	Since   int64  `json:"since,omitempty"` // unix ms when the connection came up
}

type Traffic struct {
	Uplink   int64 `json:"uplink"`
	Downlink int64 `json:"downlink"`
}

// Manager owns the lifecycle of a single running xray-core instance.
type Manager struct {
	mu              sync.Mutex
	status          Status
	instance        *core.Instance
	exceptionRoutes []string
	tunAddr         string
	tunSeq          int
	uplinkCounter   stats.Counter
	downlinkCounter stats.Counter
	sshBridge       *sshbridge.Bridge
	stopWatch       chan struct{}
}

func NewManager() *Manager {
	conntrack.Install()
	return &Manager{status: Status{State: StateStopped}}
}

func (m *Manager) Start(server profile.Server, mode Mode) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	if m.status.State == StateRunning {
		return errors.New("xray-core is already running; call Stop or Restart first")
	}

	err := m.start(server, mode)
	if err != nil {
		m.removeRoutes()
		m.status = Status{State: StateError, Message: err.Error()}
		return err
	}
	m.status = Status{State: StateRunning, Server: server.Name, Mode: mode, Since: time.Now().UnixMilli()}
	m.stopWatch = make(chan struct{})
	go m.watch(m.stopWatch)
	return nil
}

// watch keeps a long-running connection healthy: when the network changes,
// drops or comes back (or the computer wakes up), connections made over the
// old one are dead but would linger for minutes, so they're closed and apps
// reconnect at once. It also keeps the log small.
func (m *Manager) watch(stop chan struct{}) {
	const every = 3 * time.Second
	ticker := time.NewTicker(every)
	defer ticker.Stop()
	network := system.NetworkID()
	// Round(0) drops the monotonic clock, which may stand still in sleep.
	last := time.Now().Round(0)
	for {
		select {
		case <-stop:
			return
		case <-ticker.C:
		}
		trimLog(LogFilePath())

		now := time.Now().Round(0)
		slept := now.Sub(last) > 10*every
		last = now
		current := system.NetworkID()
		if current == network && !slept {
			continue
		}
		network = current
		if current != "" && !m.refreshRoutes(stop) {
			return
		}
		conntrack.CloseAll()
	}
}

// refreshRoutes re-adds the server's exception routes through the current
// gateway. It reports false if the connection stop belongs to is over.
func (m *Manager) refreshRoutes(stop chan struct{}) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.stopWatch != stop {
		return false
	}
	for _, ip := range m.exceptionRoutes {
		_ = system.RemoveExceptionRoute(ip)
		// Best effort: sockets are bound to the real adapter anyway.
		_ = system.AddExceptionRoute(ip)
	}
	return true
}

func (m *Manager) start(server profile.Server, mode Mode) error {
	if mode == ModeTUN {
		if err := prepareTUN(); err != nil {
			return fmt.Errorf("prepare TUN: %w", err)
		}
		pinned, ips, err := pinServerAddress(server)
		if err != nil {
			return err
		}
		server = pinned
		for _, ip := range ips {
			if err := system.AddExceptionRoute(ip); err != nil {
				return err
			}
			m.exceptionRoutes = append(m.exceptionRoutes, ip)
		}
		conntrack.SetInterface(system.PhysicalInterface)
	}

	// The same adapter name is reused across connections: the vendored
	// xray-core releases its Wintun adapter on Close. Only when an adapter
	// can't be opened (still held, half-removed by Windows, ...) does the
	// retry below move on to the next name.
	var tunName, tunAddr string

	// SSH servers go through a local SOCKS-to-SSH bridge; it dials the
	// (already pinned) server address, which the exception route covers.
	bridgePort := 0
	if server.Protocol == "ssh" {
		bridge, err := sshbridge.Start(server)
		if err != nil {
			return err
		}
		m.sshBridge = bridge
		bridgePort = bridge.Port
	}
	started := false
	defer func() {
		if !started {
			m.sshBridge.Close()
			m.sshBridge = nil
		}
	}()

	attempts := 1
	if mode == ModeTUN {
		attempts = 3
	}
	var instance *core.Instance
	var err error
	for attempt := 1; attempt <= attempts; attempt++ {
		slot := m.tunSeq + 1
		tunName = fmt.Sprintf("kite-tun-%d", slot)
		tunAddr = TUNAddress(slot)
		configBytes, berr := buildJSON(server, mode, tunName, bridgePort)
		if berr != nil {
			return berr
		}
		config, berr := serial.LoadJSONConfig(bytes.NewReader(configBytes))
		if berr != nil {
			return fmt.Errorf("invalid generated xray-core config: %w", berr)
		}
		instance, err = core.New(config)
		if err == nil {
			err = instance.Start()
			if err != nil {
				_ = instance.Close()
			}
		}
		// In TUN mode any failure to bring the adapter up (still held by
		// the previous session, half-removed by Windows, ...) is retried
		// with the next adapter name; only a missing wintun.dll is final.
		if err == nil || attempt == attempts || mode != ModeTUN || missingTUNDLL() {
			break
		}
		m.tunSeq++
		time.Sleep(500 * time.Millisecond)
	}
	if err != nil {
		switch {
		case mode == ModeTUN && missingTUNDLL():
			return fmt.Errorf("%w -- wintun.dll went missing right after Kite wrote it, most likely quarantined by antivirus/Windows Defender; try adding Kite's folder to your antivirus exclusions", err)
		case mode == ModeTUN && isAdapterStillReleasing(err):
			return fmt.Errorf("%w -- the previous TUN session didn't finish releasing its network adapter in time; wait a few seconds and try connecting again", err)
		}
		return err
	}

	if mode == ModeTUN {
		m.tunAddr = tunAddr
		if err := system.SetupTUNInterface(tunName, tunAddr, TUNMask, TUNDNS); err != nil {
			system.TeardownTUNInterface(tunAddr)
			m.tunAddr = ""
			_ = instance.Close()
			return fmt.Errorf("configure TUN adapter: %w", err)
		}
	}

	m.instance = instance
	started = true
	m.uplinkCounter, m.downlinkCounter = nil, nil
	if sm, ok := instance.GetFeature(stats.ManagerType()).(stats.Manager); ok && sm != nil {
		m.uplinkCounter = getOrRegisterCounter(sm, "outbound>>>proxy>>>traffic>>>uplink")
		m.downlinkCounter = getOrRegisterCounter(sm, "outbound>>>proxy>>>traffic>>>downlink")
	}
	return nil
}

// getOrRegisterCounter stands in for stats.Manager.GetOrRegisterCounter,
// which the xray-core version pinned in go.mod doesn't have yet.
func getOrRegisterCounter(m stats.Manager, name string) stats.Counter {
	if c := m.GetCounter(name); c != nil {
		return c
	}
	c, err := m.RegisterCounter(name)
	if err != nil {
		return nil
	}
	return c
}

// pinServerAddress resolves the server's hostname up front and dials its
// IP instead, keeping the hostname for SNI and the Host header. In TUN mode
// xray-core resolving the hostname itself would go through Windows DNS,
// which is routed into the tunnel -- which needs that very connection.
// Returns the IPv4 addresses that need an exception route.
func pinServerAddress(server profile.Server) (profile.Server, []string, error) {
	host := server.Address
	ips, err := net.LookupHost(host)
	if err != nil {
		return server, nil, fmt.Errorf("resolve %s: %w", host, err)
	}
	var v4 []string
	for _, ip := range ips {
		if net.ParseIP(ip).To4() != nil {
			v4 = append(v4, ip)
		}
	}
	if len(v4) == 0 {
		return server, nil, fmt.Errorf("%s has no IPv4 address; TUN mode is IPv4-only for now", host)
	}
	if net.ParseIP(host) == nil {
		extra := make(map[string]string, len(server.Extra)+2)
		for k, v := range server.Extra {
			extra[k] = v
		}
		if extra["sni"] == "" {
			extra["sni"] = firstNonEmpty(extra["host"], host)
		}
		if extra["host"] == "" {
			extra["host"] = host
		}
		server.Extra = extra
		server.Address = v4[0]
	}
	return server, v4, nil
}

// removeRoutes undoes what start set up to keep Kite out of its own tunnel.
func (m *Manager) removeRoutes() {
	conntrack.SetInterface(nil)
	for _, ip := range m.exceptionRoutes {
		_ = system.RemoveExceptionRoute(ip)
	}
	m.exceptionRoutes = nil
}

func (m *Manager) Stop() error {
	m.mu.Lock()
	defer m.mu.Unlock()

	if m.stopWatch != nil {
		close(m.stopWatch)
		m.stopWatch = nil
	}

	// Routes first: if xray leaves the adapter behind, traffic must not
	// keep flowing into it.
	if m.tunAddr != "" {
		system.TeardownTUNInterface(m.tunAddr)
		m.tunAddr = ""
	}
	var err error
	if m.instance != nil {
		err = m.instance.Close()
		m.instance = nil
		// Already-open connections would otherwise keep using the old
		// server (e.g. the previous exit country) until they go idle.
		conntrack.CloseAll()
	}
	m.sshBridge.Close()
	m.sshBridge = nil
	m.removeRoutes()
	m.uplinkCounter, m.downlinkCounter = nil, nil
	m.status = Status{State: StateStopped}
	return err
}

func (m *Manager) Restart(server profile.Server, mode Mode) error {
	if err := m.Stop(); err != nil {
		return err
	}
	return m.Start(server, mode)
}

func (m *Manager) Status() Status {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.status
}

// Traffic reads the "proxy" outbound's cumulative byte counters from
// xray-core's stats.Manager (enabled via the policy block in config.go).
func (m *Manager) Traffic() Traffic {
	m.mu.Lock()
	defer m.mu.Unlock()

	var t Traffic
	if m.uplinkCounter != nil {
		t.Uplink = m.uplinkCounter.Value()
	}
	if m.downlinkCounter != nil {
		t.Downlink = m.downlinkCounter.Value()
	}
	return t
}

// TUNAddress is the address of the n-th TUN adapter name; each has its
// own, in case an adapter that couldn't be reused still lingers.
func TUNAddress(n int) string {
	return fmt.Sprintf("172.19.%d.1", n%250)
}

func isAdapterStillReleasing(err error) bool {
	return err != nil && strings.Contains(strings.ToLower(err.Error()), "already been completed")
}
