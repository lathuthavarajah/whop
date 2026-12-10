package main

import (
	"testing"
	"time"
)

func TestParseSinceFlag(t *testing.T) {
	gotDate, err := parseSinceFlag("2026-12-01", 0)
	if err != nil {
		t.Fatalf("parseSinceFlag date: %v", err)
	}
	wantDate := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	if !gotDate.Equal(wantDate) {
		t.Fatalf("got %s, want %s", gotDate, wantDate)
	}

	gotRFC, err := parseSinceFlag("2026-12-08T15:30:00Z", 0)
	if err != nil {
		t.Fatalf("parseSinceFlag rfc3339: %v", err)
	}
	if gotRFC.Hour() != 15 || gotRFC.Minute() != 30 {
		t.Fatalf("unexpected rfc3339 parse: %s", gotRFC)
	}

	if _, err := parseSinceFlag("not-a-date", 0); err == nil {
		t.Fatalf("expected error for invalid --since")
	}
}

func TestLoadConfigPortFallback(t *testing.T) {
	t.Setenv("ADDR", "")
	t.Setenv("PORT", "9091")
	cfg := loadConfig()
	if cfg.Addr != ":9091" {
		t.Fatalf("Addr = %q, want :9091", cfg.Addr)
	}
}
