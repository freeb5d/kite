// Package geo keeps the lists of sites and addresses in the countries the
// user can open directly. They're downloaded from public GitHub projects
// that rebuild them almost daily, and never ship with Kite.
package geo

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/xtls/xray-core/app/router"
	"google.golang.org/protobuf/proto"

	"github.com/freeb5d/kite/pkg/xrayconf"
)

const (
	iranRules = "https://github.com/Chocolate4U/Iran-v2ray-rules/releases/latest/download/"
	domains   = "https://github.com/v2fly/domain-list-community/releases/latest/download/dlc.dat"
	addresses = "https://raw.githubusercontent.com/Loyalsoldier/geoip/release/dat/"
)

// sources has the download address of each country's two lists.
var sources = map[string]struct{ ip, site string }{
	"ir": {iranRules + "geoip-lite.dat", iranRules + "geosite-lite.dat"},
	"cn": {addresses + "cn.dat", domains},
	"ru": {addresses + "ru.dat", domains},
}

const (
	maxFileBytes = 64 << 20
	maxAge       = 24 * time.Hour
)

var updating sync.Mutex

// Use makes xray load its geo files from dir.
func Use(dir string) { _ = os.Setenv("xray.location.asset", dir) }

// Updated returns when country's lists were last downloaded into dir; the
// zero time if they're missing.
func Updated(dir, country string) time.Time {
	var oldest time.Time
	for _, name := range []string{xrayconf.IPFile(country), xrayconf.SiteFile(country)} {
		fi, err := os.Stat(filepath.Join(dir, name))
		if err != nil {
			return time.Time{}
		}
		if oldest.IsZero() || fi.ModTime().Before(oldest) {
			oldest = fi.ModTime()
		}
	}
	return oldest
}

// Ready returns those of countries whose lists are in dir.
func Ready(dir string, countries []string) []string {
	var ready []string
	for _, c := range countries {
		if !Updated(dir, c).IsZero() {
			ready = append(ready, c)
		}
	}
	return ready
}

// Stale returns those of countries whose lists are missing or due for an update.
func Stale(dir string, countries []string) []string {
	var stale []string
	for _, c := range countries {
		if time.Since(Updated(dir, c)) > maxAge {
			stale = append(stale, c)
		}
	}
	return stale
}

// Update downloads the newest lists of countries into dir, through the HTTP
// proxy at proxyAddr if it isn't empty. Old lists stay in place unless every
// new one arrived intact.
func Update(dir string, countries []string, proxyAddr string) error {
	updating.Lock()
	defer updating.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	transport := &http.Transport{Proxy: http.ProxyFromEnvironment}
	if proxyAddr != "" {
		transport.Proxy = http.ProxyURL(&url.URL{Scheme: "http", Host: proxyAddr})
	}
	defer transport.CloseIdleConnections()
	client := &http.Client{Transport: transport}

	fetched := map[string][]byte{} // by address; countries share some files
	get := func(address string) ([]byte, error) {
		if body, ok := fetched[address]; ok {
			return body, nil
		}
		body, err := fetch(ctx, client, address)
		if err == nil {
			fetched[address] = body
		}
		return body, err
	}
	files := map[string][]byte{}
	for _, c := range countries {
		src, ok := sources[c]
		if !ok {
			return fmt.Errorf("no site list for country %q", c)
		}
		ip, err := get(src.ip)
		if err != nil {
			return fmt.Errorf("download address list: %w", err)
		}
		site, err := get(src.site)
		if err != nil {
			return fmt.Errorf("download site list: %w", err)
		}
		if err := check(c, ip, site); err != nil {
			return err
		}
		files[xrayconf.IPFile(c)], files[xrayconf.SiteFile(c)] = ip, site
	}

	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	for name, body := range files {
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path+".new", body, 0o600); err != nil {
			return err
		}
		if err := os.Rename(path+".new", path); err != nil {
			return err
		}
	}
	return nil
}

// check makes sure the lists are whole and hold what the routing rules ask
// for; xray refuses to connect otherwise.
func check(country string, ip, site []byte) error {
	var ips router.GeoIPList
	var sites router.GeoSiteList
	if err := proto.Unmarshal(ip, &ips); err != nil {
		return fmt.Errorf("address list arrived damaged: %w", err)
	}
	if err := proto.Unmarshal(site, &sites); err != nil {
		return fmt.Errorf("site list arrived damaged: %w", err)
	}
	okIP, okSite := false, false
	for _, e := range ips.Entry {
		okIP = okIP || (strings.EqualFold(e.CountryCode, country) && len(e.Cidr) > 0)
	}
	for _, e := range sites.Entry {
		okSite = okSite || (strings.EqualFold(e.CountryCode, xrayconf.SiteList(country)) && len(e.Domain) > 0)
	}
	if !okIP || !okSite {
		return fmt.Errorf("the downloaded lists have nothing for country %q", country)
	}
	return nil
}

func fetch(ctx context.Context, client *http.Client, address string) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, address, nil)
	if err != nil {
		return nil, err
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("server answered %s", resp.Status)
	}
	return io.ReadAll(io.LimitReader(resp.Body, maxFileBytes))
}
