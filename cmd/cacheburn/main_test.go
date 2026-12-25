package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestCLIDemoFastAndDeterministic(t *testing.T) {
	start := time.Now()
	var out, errBuf bytes.Buffer
	code := run([]string{"demo", "--format", "json"}, &out, &errBuf)
	elapsed := time.Since(start)
	if code != 0 {
		t.Fatalf("demo exited %d: %s", code, errBuf.String())
	}
	if elapsed > 2*time.Second {
		t.Errorf("demo took %v, expected well under 2s", elapsed)
	}

	var parsed struct {
		Mode           string  `json:"mode"`
		TotalElapsedMs float64 `json:"total_elapsed_ms"`
		Scan           struct {
			SessionsAnalyzed  int     `json:"sessions_analyzed"`
			TurnsAnalyzed     int     `json:"turns_analyzed"`
			AvoidableWasteUSD float64 `json:"avoidable_waste_usd"`
		} `json:"scan"`
		TraceDemo []struct {
			Seq  int `json:"seq"`
			Diff struct {
				Status     string `json:"status"`
				Reason     string `json:"reason"`
				ByteOffset int    `json:"byte_offset"`
				JSONPath   string `json:"json_path"`
			} `json:"diff"`
		} `json:"trace_demo"`
	}
	if err := json.Unmarshal(out.Bytes(), &parsed); err != nil {
		t.Fatalf("invalid demo json: %v\n%s", err, out.String())
	}
	if parsed.Scan.SessionsAnalyzed == 0 || parsed.Scan.TurnsAnalyzed == 0 || parsed.Scan.AvoidableWasteUSD <= 0 {
		t.Fatalf("unexpected demo scan metrics: %+v", parsed.Scan)
	}
	if len(parsed.TraceDemo) != 3 {
		t.Fatalf("expected 3 loopback trace events, got %d", len(parsed.TraceDemo))
	}
	ev3 := parsed.TraceDemo[2]
	if ev3.Diff.Status != "PREFIX_BUSTED" || ev3.Diff.ByteOffset != 4812 || ev3.Diff.JSONPath != "tools[4].name" {
		t.Fatalf("unexpected trace event #3: %+v", ev3)
	}
}

func TestCLIScanAndShareRedaction(t *testing.T) {
	dir := t.TempDir()
	logPath := filepath.Join(dir, "session.jsonl")
	logData := strings.Join([]string{
		`{"type":"assistant","sessionId":"secret-sess-id","cwd":"/Users/alice/super-secret-repo","timestamp":"2026-12-24T10:00:00Z","message":{"id":"m1","role":"assistant","model":"claude-opus-4-6","usage":{"input_tokens":400,"cache_creation_input_tokens":80000,"cache_read_input_tokens":0,"output_tokens":300}}}`,
		`{"type":"assistant","sessionId":"secret-sess-id","cwd":"/Users/alice/super-secret-repo","timestamp":"2026-12-24T10:08:00Z","message":{"id":"m2","role":"assistant","model":"claude-opus-4-6","usage":{"input_tokens":300,"cache_creation_input_tokens":81000,"cache_read_input_tokens":0,"output_tokens":280}}}`,
	}, "\n") + "\n"
	if err := os.WriteFile(logPath, []byte(logData), 0o600); err != nil {
		t.Fatal(err)
	}

	var out, errBuf bytes.Buffer
	code := run([]string{"scan", "--dir", dir, "--since", "all", "--share", "--format", "text"}, &out, &errBuf)
	if code != 0 {
		t.Fatalf("scan exited %d: %s", code, errBuf.String())
	}
	txt := out.String()
	for _, forbidden := range []string{"super-secret-repo", "secret-sess-id", "alice", dir} {
		if strings.Contains(txt, forbidden) {
			t.Errorf("--share output leaked %q:\n%s", forbidden, txt)
		}
	}
	if !strings.Contains(txt, "TTL_IDLE_CLIFF") || !strings.Contains(txt, "project-01") {
		t.Errorf("expected TTL_IDLE_CLIFF and project-01 in output:\n%s", txt)
	}

	// Verify markdown output works cleanly
	out.Reset()
	code = run([]string{"scan", "--dir", dir, "--since", "all", "--format", "markdown"}, &out, &errBuf)
	if code != 0 || !strings.Contains(out.String(), "## cacheburn Prompt-Cache Report") {
		t.Fatalf("markdown scan failed: code=%d out=%s", code, out.String())
	}
}

func TestCLIVersionPricingAndErrors(t *testing.T) {
	var out, errBuf bytes.Buffer
	if code := run([]string{"version"}, &out, &errBuf); code != 0 || !strings.Contains(out.String(), "cacheburn ") {
		t.Fatalf("version failed: code=%d out=%q", code, out.String())
	}
	out.Reset()
	if code := run([]string{"pricing"}, &out, &errBuf); code != 0 || !strings.Contains(out.String(), "claude-opus-4-6") {
		t.Fatalf("pricing failed: code=%d out=%q", code, out.String())
	}
	out.Reset()
	errBuf.Reset()
	if code := run([]string{"unknown-cmd"}, &out, &errBuf); code != 2 {
		t.Fatalf("expected exit 2 for unknown-cmd, got %d", code)
	}
}
