package xray

import (
	"os"
	"path/filepath"
	"testing"
)

func TestLogLevelAndTrim(t *testing.T) {
	if logLevel() != "warning" {
		t.Fatalf("default level = %q, want warning", logLevel())
	}
	SetLogCriticalOnly(true)
	if logLevel() != "error" {
		t.Fatalf("critical-only level = %q, want error", logLevel())
	}
	SetLogCriticalOnly(false)

	p := filepath.Join(t.TempDir(), "xray.log")
	if err := os.WriteFile(p, make([]byte, maxLogBytes+1), 0o600); err != nil {
		t.Fatal(err)
	}
	trimLog(p)
	if _, err := os.Stat(p); !os.IsNotExist(err) {
		t.Fatal("oversized log was not removed")
	}
	if err := os.WriteFile(p, []byte("small"), 0o600); err != nil {
		t.Fatal(err)
	}
	trimLog(p)
	if _, err := os.Stat(p); err != nil {
		t.Fatal("small log was removed")
	}
}
