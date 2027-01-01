package xrayconf

import (
	_ "embed"
	"strings"
)

// iran.txt lists the IPv4 ranges registered to Iran in RIPE NCC's public
// delegation statistics (delegated-ripencc-extended-latest), merged.
//
//go:embed iran.txt
var iranRanges string

// iranDomains are Iran's top-level domains (.ir and its Persian form).
// Iranian sites under other domains are recognised by their address.
var iranDomains = []string{"domain:ir", "domain:xn--mgba3a4f16a"}

// Values for Options.SplitMode.
const (
	SplitInclude = "include" // only SplitApps use the tunnel
	SplitExclude = "exclude" // everything except SplitApps uses it
)

type rule = map[string]interface{}

// routingRules lists xray's routing rules in order of precedence; traffic
// that matches none goes to the first outbound, the proxy.
func routingRules(o Options, interceptDNS bool) []rule {
	var rules []rule
	add := func(outbound string, r rule) {
		r["type"], r["outboundTag"] = "field", outbound
		rules = append(rules, r)
	}
	split := o.TUN && len(o.SplitApps) > 0
	include := split && o.SplitMode == SplitInclude

	if o.DirectIran || split {
		// xray's own DNS lookups, before the rules below can catch them.
		if len(o.IranDNS) > 0 {
			add("direct", rule{"inboundTag": []string{"dns-direct"}})
		}
		add("proxy", rule{"inboundTag": []string{"dns-in"}})
	}
	if interceptDNS {
		add("dns-out", rule{"network": "udp", "port": "53"})
	}
	if split && o.SplitMode == SplitExclude {
		add("direct", rule{"inboundTag": []string{"tun-in"}, "process": o.SplitApps})
	}
	if o.DirectIran {
		add("direct", rule{"domain": iranDomains})
		add("direct", rule{"ip": strings.Fields(iranRanges)})
	}
	if include {
		// "self/" is Kite: its update checks and subscriptions stay tunnelled.
		apps := append([]string{"self/"}, o.SplitApps...)
		add("block", rule{"inboundTag": []string{"tun-in"}, "network": "udp", "port": "443", "process": apps})
		add("proxy", rule{"inboundTag": []string{"tun-in"}, "process": apps})
		add("direct", rule{"inboundTag": []string{"tun-in"}})
	}
	if interceptDNS {
		// Block QUIC (HTTP/3 over UDP 443): browsers fall back to TCP at
		// once. Many servers route UDP differently from TCP (often out of
		// the entry server's own location), so QUIC traffic would exit in
		// the wrong country; TCP is also more reliable through a tunnel.
		add("block", rule{"network": "udp", "port": "443"})
		if o.DirectPrivate {
			add("direct", rule{"ip": privateNets})
		}
	}
	return rules
}
