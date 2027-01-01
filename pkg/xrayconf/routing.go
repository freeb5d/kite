package xrayconf

// countries are those whose sites can skip the tunnel: their top-level
// domains (with the non-Latin forms) and the name of their list of other
// sites in the geosite file.
var countries = map[string]struct {
	tlds []string
	list string
}{
	"ir": {[]string{"domain:ir", "domain:xn--mgba3a4f16a"}, "category-ir"},
	"cn": {[]string{"domain:cn", "domain:xn--fiqs8s", "domain:xn--fiqz9s"}, "cn"},
	"ru": {[]string{"domain:ru", "domain:su", "domain:xn--p1ai"}, "category-ru"},
}

// KnownCountry reports whether code ("ir") works in Options.DirectCountries.
func KnownCountry(code string) bool { _, ok := countries[code]; return ok }

// IPFile and SiteFile name the files a country's lists are read from, in
// xray's asset folder; SiteList is the list's name inside the latter.
func IPFile(code string) string   { return code + "-ip.dat" }
func SiteFile(code string) string { return code + "-site.dat" }
func SiteList(code string) string { return countries[code].list }

func topLevelDomains(codes []string) []string {
	var tlds []string
	for _, c := range codes {
		tlds = append(tlds, countries[c].tlds...)
	}
	return tlds
}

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

	direct := len(o.DirectCountries) > 0

	if direct || split {
		// xray's own DNS lookups, before the rules below can catch them.
		if len(o.LocalDNS) > 0 {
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
	if direct {
		add("direct", rule{"domain": topLevelDomains(o.DirectCountries)})
	}
	for _, c := range o.GeoCountries {
		add("direct", rule{"domain": []string{"ext:" + SiteFile(c) + ":" + SiteList(c)}})
		add("direct", rule{"ip": []string{"ext:" + IPFile(c) + ":" + c}})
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
