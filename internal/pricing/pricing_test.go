package pricing

import (
	"math"
	"os"
	"path/filepath"
	"testing"
)

func TestDefaultTableLookups(t *testing.T) {
	tbl := DefaultTable()

	cases := []struct {
		raw       string
		wantOK    bool
		wantInput float64
		wantRead  float64
		wantWrite float64
	}{
		{"claude-opus-4-6", true, 5.00, 0.50, 6.25},
		{"claude-opus-4.6", true, 5.00, 0.50, 6.25},
		{"claude-opus-4-5-20251101", true, 5.00, 0.50, 6.25},
		{"claude-opus-4-20250514", true, 15.00, 1.50, 18.75},
		{"claude-sonnet-4-6", true, 3.00, 0.30, 3.75},
		{"anthropic/claude-sonnet-4-5-20250929", true, 3.00, 0.30, 3.75},
		{"claude-haiku-4-5-20251001", true, 1.00, 0.10, 1.25},
		{"gpt-5.2-codex", true, 1.75, 0.175, 1.75},
		{"openai/gpt-5.2-2026-01-15", true, 1.75, 0.175, 1.75},
		{"gpt-5-codex", true, 1.25, 0.125, 1.25},
		{"o3-2025-04-16", true, 2.00, 0.50, 2.00},
		{"o4-mini-2025-04-16", true, 1.10, 0.275, 1.10},
		{"o30-future", false, 0, 0, 0},
		{"gpt-50", false, 0, 0, 0},
		{"totally-unknown-model", false, 0, 0, 0},
	}

	for _, tc := range cases {
		p, ok := tbl.Lookup(tc.raw)
		if ok != tc.wantOK {
			t.Errorf("Lookup(%q) ok=%v, want %v", tc.raw, ok, tc.wantOK)
			continue
		}
		if !ok {
			continue
		}
		if math.Abs(p.InputPerMTok-tc.wantInput) > 1e-9 ||
			math.Abs(p.CacheReadPerMTok-tc.wantRead) > 1e-9 ||
			math.Abs(p.CacheWrite5mPerMTok-tc.wantWrite) > 1e-9 {
			t.Errorf("Lookup(%q) = (in=%.3f, read=%.3f, write=%.3f), want (%.3f, %.3f, %.3f)",
				tc.raw, p.InputPerMTok, p.CacheReadPerMTok, p.CacheWrite5mPerMTok,
				tc.wantInput, tc.wantRead, tc.wantWrite)
		}
	}
}

func TestLoadOverridesFile(t *testing.T) {
	dir := t.TempDir()

	// Map format override
	mapPath := filepath.Join(dir, "pricing-map.json")
	content := `{
		"custom-local-70b": {
			"provider": "local",
			"input_per_mtok": 0.40,
			"cache_write_5m_per_mtok": 0.40,
			"cache_read_per_mtok": 0.04,
			"output_per_mtok": 1.20
		},
		"claude-sonnet-4-6": {
			"input_per_mtok": 2.50,
			"cache_write_5m_per_mtok": 3.125,
			"cache_read_per_mtok": 0.25
		}
	}`
	if err := os.WriteFile(mapPath, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}

	tbl, err := LoadOverridesFile(mapPath)
	if err != nil {
		t.Fatalf("LoadOverridesFile failed: %v", err)
	}
	p, ok := tbl.Lookup("custom-local-70b")
	if !ok || p.InputPerMTok != 0.40 || p.CacheReadPerMTok != 0.04 {
		t.Fatalf("unexpected custom model pricing: ok=%v, %+v", ok, p)
	}
	p2, ok := tbl.Lookup("claude-sonnet-4-6")
	if !ok || p2.InputPerMTok != 2.50 || p2.CacheReadPerMTok != 0.25 {
		t.Fatalf("expected overridden claude-sonnet-4-6, got %+v", p2)
	}

	// Array format + negative validation
	badPath := filepath.Join(dir, "bad.json")
	if err := os.WriteFile(badPath, []byte(`[{"name":"bad","input_per_mtok":-1}]`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadOverridesFile(badPath); err == nil {
		t.Fatal("expected error for negative rate")
	}
}
