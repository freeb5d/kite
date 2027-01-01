package conntrack

import (
	"context"
	"errors"
	"io"
	gonet "net"
	"testing"
	"time"

	"github.com/xtls/xray-core/common/net"
	"github.com/xtls/xray-core/transport/internet"
)

func TestCloseAllDropsLiveConnections(t *testing.T) {
	Install()
	ln, err := gonet.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go io.Copy(io.Discard, c)
		}
	}()
	port := ln.Addr().(*gonet.TCPAddr).Port
	c, err := internet.DialSystem(context.Background(), net.TCPDestination(net.LocalHostIP, net.Port(port)), nil)
	if err != nil {
		t.Fatal(err)
	}
	if Count() != 1 {
		t.Fatalf("tracked %d, want 1", Count())
	}
	CloseAll()
	if Count() != 0 {
		t.Fatalf("tracked %d after CloseAll", Count())
	}
	if _, err := c.Write([]byte("x")); err == nil {
		t.Fatal("write on a closed connection succeeded")
	}
}

func TestOfflineDialsFailAtOnce(t *testing.T) {
	Install()
	offline := errors.New("offline")
	SetInterface(func() (string, error) { return "", offline })
	defer SetInterface(nil)

	if _, err := DialTCP("192.0.2.1:443", time.Second); !errors.Is(err, offline) {
		t.Fatalf("err = %v, want offline", err)
	}
	// Loopback (the SSH bridge) isn't tied to an adapter.
	ln, err := gonet.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	c, err := DialTCP(ln.Addr().String(), time.Second)
	if err != nil {
		t.Fatal(err)
	}
	c.Close()
}

func TestEndedConnectionsAreForgotten(t *testing.T) {
	Install()
	CloseAll()
	ln, err := gonet.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	go func() {
		c, err := ln.Accept()
		if err == nil {
			c.Close() // the peer hangs up straight away
		}
	}()
	port := ln.Addr().(*gonet.TCPAddr).Port
	c, err := internet.DialSystem(context.Background(), net.TCPDestination(net.LocalHostIP, net.Port(port)), nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.Read(make([]byte, 1)); err == nil {
		t.Fatal("expected EOF")
	}
	// Never closed by its user, but it ended: it must not stay tracked.
	if Count() != 0 {
		t.Fatalf("tracked %d after EOF, want 0", Count())
	}
}

// Direct UDP, Hysteria2 and mKCP only work with sockets of this type.
func TestUDPKeepsXrayType(t *testing.T) {
	Install()
	peer, err := gonet.ListenPacket("udp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer peer.Close()
	port := peer.LocalAddr().(*gonet.UDPAddr).Port
	before := Count()
	c, err := internet.DialSystem(context.Background(), net.UDPDestination(net.LocalHostIP, net.Port(port)), nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := c.(*internet.PacketConnWrapper); !ok {
		t.Fatalf("got %T", c)
	}
	if Count() != before+1 {
		t.Fatal("UDP socket isn't tracked")
	}
	if _, err := c.Write([]byte("hi")); err != nil {
		t.Fatal(err)
	}
	b := make([]byte, 8)
	_ = peer.SetReadDeadline(time.Now().Add(5 * time.Second))
	n, from, err := peer.ReadFrom(b)
	if err != nil || string(b[:n]) != "hi" {
		t.Fatalf("peer got %q, %v", b[:n], err)
	}
	if _, err := peer.WriteTo([]byte("yo"), from); err != nil {
		t.Fatal(err)
	}
	_ = c.SetReadDeadline(time.Now().Add(5 * time.Second))
	if n, err := c.Read(b); err != nil || string(b[:n]) != "yo" {
		t.Fatalf("read %q, %v", b[:n], err)
	}
	c.Close()
	if Count() != before {
		t.Fatal("closed UDP socket still tracked")
	}
}
