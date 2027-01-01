// Package geo keeps the lists of Iranian sites and addresses that the
// "open Iranian sites directly" option routes by. They're downloaded from
// GitHub, where they're rebuilt daily, and never ship with Kite.
package geo

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

const source = "https://github.com/Chocolate4U/Iran-v2ray-rules/releases/latest/download/"

// files maps the names xray looks for to the (small, Iran-only) ones on GitHub.
var files = map[string]string{
	"geoip.dat":   "geoip-lite.dat",
	"geosite.dat": "geosite-lite.dat",
}

const (
	maxFileBytes = 64 << 20
	maxAge       = 24 * time.Hour
)

var updating sync.Mutex

// Use makes xray load its geo files from dir.
func Use(dir string) { _ = os.Setenv("xray.location.asset", dir) }

// Updated returns when the files in dir were last downloaded; the zero time
// if any is missing.
func Updated(dir string) time.Time {
	var oldest time.Time
	for name := range files {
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

// Stale reports whether the files in dir are missing or due for an update.
func Stale(dir string) bool { return time.Since(Updated(dir)) > maxAge }

// Update downloads the newest files into dir, through the HTTP proxy at
// proxyAddr if it isn't empty. The old files stay in place unless every new
// one arrived intact.
func Update(dir, proxyAddr string) error {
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

	data := map[string][]byte{}
	for name, remote := range files {
		body, err := fetch(ctx, client, source+remote)
		if err != nil {
			return fmt.Errorf("download %s: %w", remote, err)
		}
		sum, err := fetch(ctx, client, source+remote+".sha256sum")
		if err != nil {
			return fmt.Errorf("download %s checksum: %w", remote, err)
		}
		want, _, _ := strings.Cut(strings.TrimSpace(string(sum)), " ")
		if got := sha256.Sum256(body); !strings.EqualFold(want, hex.EncodeToString(got[:])) {
			return fmt.Errorf("%s arrived damaged, try again", remote)
		}
		data[name] = body
	}

	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	for name, body := range data {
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
