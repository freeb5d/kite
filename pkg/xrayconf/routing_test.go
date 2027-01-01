package xrayconf

import (
	"bytes"
	"context"
	gonet "net"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/xtls/xray-core/common/net"
	"github.com/xtls/xray-core/common/session"
	"github.com/xtls/xray-core/core"
	"github.com/xtls/xray-core/features/routing"
	routingsession "github.com/xtls/xray-core/features/routing/session"
	"github.com/xtls/xray-core/infra/conf/serial"

	"github.com/freeb5d/kite/internal/geo"
	"github.com/freeb5d/kite/pkg/profile"
)

// router builds the config for o and returns where a connection would go.
func router(t *testing.T, o Options) func(inbound string, src, dst net.Destination, site string) string {
	t.Helper()
	s := profile.Server{Protocol: "trojan", Address: "192.0.2.1", Port: 443, Password: "pw", Extra: map[string]string{"security": "tls"}}
	cfg, err := Build(s, o)
	if err != nil {
		t.Fatal(err)
	}
	config, err := serial.LoadJSONConfig(bytes.NewReader(cfg))
	if err != nil {
		t.Fatalf("xray rejected config: %v", err)
	}
	config.Inbound = nil // no TUN adapter in tests
	instance, err := core.New(config)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { instance.Close() })
	r := instance.GetFeature(routing.RouterType()).(routing.Router)
	return func(inbound string, src, dst net.Destination, site string) string {
		out := &session.Outbound{Target: dst}
		if site != "" {
			out.RouteTarget = net.TCPDestination(net.DomainAddress(site), dst.Port)
		}
		ctx := session.ContextWithInbound(context.Background(), &session.Inbound{Tag: inbound, Source: src})
		ctx = session.ContextWithOutbounds(ctx, []*session.Outbound{out})
		route, err := r.PickRoute(routingsession.AsRoutingContext(ctx))
		if err != nil {
			return "proxy" // no rule: first outbound
		}
		return route.GetOutboundTag()
	}
}

func tcp(ip string) net.Destination { return net.TCPDestination(net.ParseAddress(ip), 443) }
func udp(ip string, port net.Port) net.Destination {
	return net.UDPDestination(net.ParseAddress(ip), port)
}

func expect(t *testing.T, name, got, want string) {
	t.Helper()
	if got != want {
		t.Errorf("%s: goes to %q, want %q", name, got, want)
	}
}

func TestDirectIran(t *testing.T) {
	dir := t.TempDir()
	if err := geo.Update(dir, ""); err != nil {
		t.Fatal(err)
	}
	geo.Use(dir)
	if geo.Stale(dir) {
		t.Error("files are stale right after an update")
	}
	none := net.Destination{}
	const iran, abroad = "2.144.1.1", "93.184.216.34"
	pick := router(t, Options{TUN: true, DirectIran: true, IranGeo: true, IranDNS: []string{"192.168.1.1"}})
	expect(t, "Iranian .com site", pick("tun-in", none, tcp(abroad), "www.digikala.com"), "direct")
	expect(t, "Telegram", pick("tun-in", none, tcp(abroad), "web.telegram.org"), "proxy")
	expect(t, "Iranian address", pick("tun-in", none, tcp(iran), ""), "direct")
	expect(t, "Iranian QUIC", pick("tun-in", none, udp(iran, 443), ""), "direct")
	expect(t, ".ir site hosted abroad", pick("tun-in", none, tcp(abroad), "www.example.ir"), "direct")
	expect(t, "foreign site", pick("tun-in", none, tcp(abroad), "example.com"), "proxy")
	expect(t, "name merely ending in ir", pick("tun-in", none, tcp(abroad), "example.fakeir"), "proxy")
	expect(t, "foreign QUIC", pick("tun-in", none, udp(abroad, 443), ""), "block")
	expect(t, "app's DNS", pick("tun-in", none, udp("1.1.1.1", 53), ""), "dns-out")
	expect(t, "local DNS lookup", pick("dns-direct", none, udp("192.168.1.1", 53), ""), "direct")
	expect(t, "encrypted DNS lookup", pick("dns-in", none, tcp("1.1.1.1"), ""), "proxy")

	pick = router(t, Options{HTTPPort: 2080, DirectIran: true, IranGeo: true})
	expect(t, "proxy mode, .ir", pick("http-in", none, net.TCPDestination(net.DomainAddress("example.ir"), 443), ""), "direct")
	expect(t, "proxy mode, Iranian address", pick("http-in", none, tcp(iran), ""), "direct")
	expect(t, "proxy mode, foreign", pick("http-in", none, tcp(abroad), ""), "proxy")
	expect(t, "proxy mode, DNS lookup", pick("dns-in", none, tcp("1.1.1.1"), ""), "proxy")
}

// Before the lists are downloaded, .ir still works.
func TestDirectIranWithoutLists(t *testing.T) {
	geo.Use(t.TempDir())
	pick := router(t, Options{TUN: true, DirectIran: true})
	expect(t, ".ir site", pick("tun-in", net.Destination{}, tcp("93.184.216.34"), "example.ir"), "direct")
	expect(t, "foreign site", pick("tun-in", net.Destination{}, tcp("93.184.216.34"), "example.com"), "proxy")
}

func TestSplitTunnel(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("split tunnel is Windows-only")
	}
	// Sockets of this very process stand in for an app's.
	ln, err := gonet.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	c, err := gonet.Dial("tcp", ln.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	// Dual-stack UDP socket, as browsers and games open.
	u, err := gonet.ListenPacket("udp", ":0")
	if err != nil {
		t.Fatal(err)
	}
	defer u.Close()
	src := net.DestinationFromAddr(c.LocalAddr())
	usrc := net.UDPDestination(net.LocalHostIP, net.Port(u.LocalAddr().(*gonet.UDPAddr).Port))

	exe, _ := os.Executable()
	name := strings.ToUpper(filepath.Base(exe))
	folder := filepath.ToSlash(filepath.Dir(exe)) + "/"
	dst := tcp("93.184.216.34")

	for _, app := range []string{name, folder} {
		pick := router(t, Options{TUN: true, SplitMode: SplitExclude, SplitApps: []string{app}})
		expect(t, "excluded app", pick("tun-in", src, dst, ""), "direct")
		expect(t, "excluded app, UDP", pick("tun-in", usrc, udp("93.184.216.34", 443), ""), "direct")
		expect(t, "excluded app using the local proxy", pick("http-in", src, dst, ""), "proxy")
	}
	pick := router(t, Options{TUN: true, SplitMode: SplitExclude, SplitApps: []string{"other.exe"}})
	expect(t, "app that isn't excluded", pick("tun-in", src, dst, ""), "proxy")

	// A process outside the list; Kite itself ("self/") is always included,
	// so an unknown source port stands in for another app.
	stranger := net.TCPDestination(net.LocalHostIP, 1)
	pick = router(t, Options{TUN: true, SplitMode: SplitInclude, SplitApps: []string{name}})
	expect(t, "included app", pick("tun-in", src, dst, ""), "proxy")
	expect(t, "included app, QUIC", pick("tun-in", usrc, udp("93.184.216.34", 443), ""), "block")
	expect(t, "included app, other UDP", pick("tun-in", usrc, udp("93.184.216.34", 3478), ""), "proxy")
	expect(t, "other app", pick("tun-in", stranger, dst, ""), "direct")
	expect(t, "other app, QUIC", pick("tun-in", net.UDPDestination(net.LocalHostIP, 1), udp("93.184.216.34", 443), ""), "direct")
	expect(t, "DNS", pick("tun-in", stranger, udp("1.1.1.1", 53), ""), "dns-out")
	expect(t, "encrypted DNS lookup", pick("dns-in", net.Destination{}, tcp("1.1.1.1"), ""), "proxy")
}
