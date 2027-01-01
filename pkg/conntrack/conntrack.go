// Package conntrack closes xray-core's live outbound connections on demand.
//
// Closing an xray-core instance stops its listeners, but connections that
// are already open keep flowing through the old server until they go idle
// (minutes). After switching servers, a browser's kept-alive connections
// would still exit through the previous location. Install wraps xray's
// system dialer so every outbound socket is recorded, and CloseAll drops
// them all when a connection stops.
package conntrack

import (
	"context"
	gonet "net"
	"sync"
	"sync/atomic"
	"time"

	"google.golang.org/protobuf/proto"

	"github.com/xtls/xray-core/common/net"
	"github.com/xtls/xray-core/transport/internet"
)

var (
	once  sync.Once
	mu    sync.Mutex
	conns = map[*conn]struct{}{}
)

// Install routes xray-core's outbound dialing through the tracker. Safe to
// call more than once.
func Install() {
	once.Do(func() {
		internet.UseAlternativeSystemDialer(&dialer{inner: &internet.DefaultSystemDialer{}})
	})
}

// bindTo names the network adapter outbound sockets must use; nil = any.
var bindTo atomic.Pointer[func() (string, error)]

// SetInterface makes every outbound socket use the adapter f names, whatever
// the routing table says; nil turns that off. In TUN mode this keeps Kite's
// own connections out of its own tunnel: relying on the server's host route
// isn't enough, because Windows drops it when the network goes down, and each
// connection then re-enters the tunnel as a new one, without end. When f
// fails (offline) the dial fails at once.
func SetInterface(f func() (string, error)) {
	if f == nil {
		bindTo.Store(nil)
		return
	}
	bindTo.Store(&f)
}

func bind(dest net.Destination, sockopt *internet.SocketConfig) (*internet.SocketConfig, error) {
	f := bindTo.Load()
	if f == nil || (dest.Address.Family().IsIP() && dest.Address.IP().IsLoopback()) ||
		(sockopt != nil && sockopt.Interface != "") {
		return sockopt, nil
	}
	name, err := (*f)()
	if err != nil {
		return nil, err
	}
	if sockopt == nil {
		return &internet.SocketConfig{Interface: name}, nil
	}
	sockopt = proto.Clone(sockopt).(*internet.SocketConfig)
	sockopt.Interface = name
	return sockopt, nil
}

// DialTCP dials addr the way xray's outbounds do (same adapter, tracked).
func DialTCP(addr string, timeout time.Duration) (gonet.Conn, error) {
	dest, err := net.ParseDestination("tcp:" + addr)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	return internet.DialSystem(ctx, dest, nil)
}

// CloseAll closes every outbound connection opened so far.
func CloseAll() {
	mu.Lock()
	list := make([]*conn, 0, len(conns))
	for c := range conns {
		list = append(list, c)
	}
	conns = map[*conn]struct{}{}
	mu.Unlock()
	for _, c := range list {
		_ = c.Conn.Close()
	}
}

// Count reports how many tracked connections are open (for tests).
func Count() int {
	mu.Lock()
	defer mu.Unlock()
	return len(conns)
}

type dialer struct{ inner internet.SystemDialer }

func (d *dialer) Dial(ctx context.Context, src net.Address, dest net.Destination, sockopt *internet.SocketConfig) (net.Conn, error) {
	sockopt, err := bind(dest, sockopt)
	if err != nil {
		return nil, err
	}
	c, err := d.inner.Dial(ctx, src, dest, sockopt)
	if err != nil {
		return nil, err
	}
	t := &conn{Conn: c}
	mu.Lock()
	conns[t] = struct{}{}
	mu.Unlock()
	// xray's UDP protocols (direct UDP, Hysteria2, mKCP) look for this exact
	// type, so it's rebuilt around the tracked socket.
	if w, ok := c.(*internet.PacketConnWrapper); ok {
		return &internet.PacketConnWrapper{PacketConn: &packetConn{conn: t, pc: w.PacketConn}, Dest: w.Dest}, nil
	}
	if pc, ok := c.(gonet.PacketConn); ok {
		return &packetConn{conn: t, pc: pc}, nil
	}
	return t, nil
}

func (d *dialer) DestIpAddress() net.IP { return d.inner.DestIpAddress() }

type conn struct {
	gonet.Conn
	closeOnce sync.Once
}

// untrack forgets c without closing it. Called as soon as the connection
// fails or ends: xray doesn't always Close the exact wrapper it was handed
// (it may drop it once the peer is gone), and a forgotten entry would keep
// the connection's memory alive for good -- slowly growing until Android
// kills the app.
func (c *conn) untrack() {
	mu.Lock()
	delete(conns, c)
	mu.Unlock()
}

func (c *conn) Read(b []byte) (int, error) {
	n, err := c.Conn.Read(b)
	if err != nil {
		c.untrack()
	}
	return n, err
}

func (c *conn) Write(b []byte) (int, error) {
	n, err := c.Conn.Write(b)
	if err != nil {
		c.untrack()
	}
	return n, err
}

func (c *conn) Close() error {
	var err error
	c.closeOnce.Do(func() {
		c.untrack()
		err = c.Conn.Close()
	})
	return err
}

// packetConn keeps the PacketConn methods of UDP sockets (QUIC needs them).
type packetConn struct {
	*conn
	pc gonet.PacketConn
}

func (p *packetConn) ReadFrom(b []byte) (int, gonet.Addr, error) {
	n, a, err := p.pc.ReadFrom(b)
	if err != nil {
		p.untrack()
	}
	return n, a, err
}

func (p *packetConn) WriteTo(b []byte, a gonet.Addr) (int, error) {
	n, err := p.pc.WriteTo(b, a)
	if err != nil {
		p.untrack()
	}
	return n, err
}
