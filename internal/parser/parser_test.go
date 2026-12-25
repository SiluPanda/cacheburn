package parser

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestParseMultiAgentAndDeduplication(t *testing.T) {
	root := t.TempDir()
	claudeDir := filepath.Join(root, "claude")
	codexDir := filepath.Join(root, "codex")
	ocDir := filepath.Join(root, "opencode")
	for _, d := range []string{claudeDir, codexDir, ocDir} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}

	// 1. Claude Code JSONL with streaming duplicates, compact_boundary, and a >100KB payload line
	hugeSyntheticText := strings.Repeat("SYNTHETIC_DUMMY_CONTENT_NEVER_EXTRACTED ", 3200)
	claudeLog := strings.Join([]string{
		fmt.Sprintf(`{"type":"assistant","sessionId":"c1","cwd":"/workspace/billing-api","timestamp":"2026-12-20T10:00:00Z","message":{"id":"m1","role":"assistant","model":"claude-sonnet-4-6","content":[{"type":"text","text":"%s"}],"usage":{"input_tokens":200,"cache_creation_input_tokens":50000,"cache_read_input_tokens":0,"output_tokens":1}}}`, hugeSyntheticText),
		`{"type":"assistant","sessionId":"c1","cwd":"/workspace/billing-api","timestamp":"2026-12-20T10:00:02Z","message":{"id":"m1","role":"assistant","model":"claude-sonnet-4-6","usage":{"input_tokens":200,"cache_creation_input_tokens":50000,"cache_read_input_tokens":0,"output_tokens":420}}}`,
		`{"type":"system","subtype":"compact_boundary","sessionId":"c1","timestamp":"2026-12-20T10:01:00Z"}`,
		`{"type":"assistant","sessionId":"c1","cwd":"/workspace/billing-api","timestamp":"2026-12-20T10:01:05Z","message":{"id":"m2","role":"assistant","model":"claude-sonnet-4-6","usage":{"input_tokens":150,"cache_creation_input_tokens":18000,"cache_read_input_tokens":0,"output_tokens":310}}}`,
		`{not valid json line that should be skipped`,
	}, "\n") + "\n"
	if err := os.WriteFile(filepath.Join(claudeDir, "c1.jsonl"), []byte(claudeLog), 0o600); err != nil {
		t.Fatal(err)
	}

	// 2. Codex CLI JSONL with duplicate telemetry tick and total_token_usage delta fallback
	codexLog := strings.Join([]string{
		`{"type":"session_meta","timestamp":"2026-12-21T10:00:00Z","payload":{"id":"x1","cwd":"/workspace/search-worker","model":"gpt-5.2-codex"}}`,
		`{"type":"event_msg","timestamp":"2026-12-21T10:00:05Z","payload":{"type":"token_count","info":{"last_token_usage":{"input_tokens":40000,"cached_input_tokens":0,"output_tokens":300},"total_token_usage":{"input_tokens":40000,"cached_input_tokens":0,"output_tokens":300}}}}`,
		`{"type":"event_msg","timestamp":"2026-12-21T10:00:06Z","payload":{"type":"token_count","info":{"last_token_usage":{"input_tokens":40000,"cached_input_tokens":0,"output_tokens":300},"total_token_usage":{"input_tokens":40000,"cached_input_tokens":0,"output_tokens":300}}}}`,
		`{"type":"event_msg","timestamp":"2026-12-21T10:00:40Z","payload":{"type":"token_count","info":{"total_token_usage":{"input_tokens":82000,"cached_input_tokens":39000,"output_tokens":650}}}}`,
	}, "\n") + "\n"
	if err := os.WriteFile(filepath.Join(codexDir, "rollout-x1.jsonl"), []byte(codexLog), 0o600); err != nil {
		t.Fatal(err)
	}

	// 3. OpenCode both JSONL step_finish and standalone storage JSON object
	ocJSONL := `{"type":"step_finish","timestamp":1797933600000,"sessionID":"o1","modelID":"anthropic/claude-sonnet-4-5","project":"demo-repo","part":{"type":"step-finish","tokens":{"input":300,"output":220,"cache":{"read":28000,"write":1200}}}}` + "\n"
	if err := os.WriteFile(filepath.Join(ocDir, "o1.jsonl"), []byte(ocJSONL), 0o600); err != nil {
		t.Fatal(err)
	}
	ocSingle := `{"sessionID":"o1","modelID":"anthropic/claude-sonnet-4-5","directory":"/workspace/demo-repo","time":{"completed":1797933645000},"tokens":{"input":250,"output":180,"cache":{"read":29500,"write":900}}}`
	if err := os.WriteFile(filepath.Join(ocDir, "msg_02.json"), []byte(ocSingle), 0o600); err != nil {
		t.Fatal(err)
	}

	now := time.Date(2026, 12, 25, 12, 0, 0, 0, time.UTC)
	res, err := DiscoverAndParse(ScanOptions{
		Dir:   root,
		Agent: AgentAll,
		Since: 30 * 24 * time.Hour,
		Now:   now,
	})
	if err != nil {
		t.Fatalf("DiscoverAndParse failed: %v", err)
	}
	if len(res.Sessions) != 3 {
		t.Fatalf("got %d sessions, want 3", len(res.Sessions))
	}

	byAgent := map[AgentKind]Session{}
	for _, s := range res.Sessions {
		byAgent[s.Agent] = s
	}

	// Verify Claude deduplication + compaction marker + >100KB line support
	cs := byAgent[AgentClaude]
	if len(cs.Turns) != 2 {
		t.Fatalf("claude turns = %d, want 2 (deduplicated)", len(cs.Turns))
	}
	if cs.Turns[0].OutputTokens != 420 || cs.Turns[0].CacheCreationTokens != 50000 {
		t.Errorf("unexpected claude turn 0: %+v", cs.Turns[0])
	}
	if !cs.Turns[1].HasExplicitCompaction {
		t.Errorf("expected HasExplicitCompaction=true on claude turn 1")
	}

	// Verify Codex duplicate suppression + cumulative delta extraction + uncached normalization
	xs := byAgent[AgentCodex]
	if len(xs.Turns) != 2 {
		t.Fatalf("codex turns = %d, want 2 (duplicate tick dropped)", len(xs.Turns))
	}
	if xs.Turns[1].CacheReadTokens != 39000 || xs.Turns[1].InputTokens != 3000 {
		t.Errorf("unexpected codex turn 1 normalized tokens: %+v", xs.Turns[1])
	}

	// Verify OpenCode merged JSONL + JSON object turns into session o1
	osess := byAgent[AgentOpenCode]
	if len(osess.Turns) != 2 {
		t.Fatalf("opencode turns = %d, want 2", len(osess.Turns))
	}
	if osess.Turns[0].CacheReadTokens != 28000 || osess.Turns[1].CacheReadTokens != 29500 {
		t.Errorf("unexpected opencode turns: %+v", osess.Turns)
	}

	// Verify --agent filtering
	onlyCodex, err := DiscoverAndParse(ScanOptions{Dir: root, Agent: AgentCodex, Since: 30 * 24 * time.Hour, Now: now})
	if err != nil || len(onlyCodex.Sessions) != 1 || onlyCodex.Sessions[0].Agent != AgentCodex {
		t.Fatalf("agent filter failed: err=%v sessions=%d", err, len(onlyCodex.Sessions))
	}
}

func TestParseSinceDuration(t *testing.T) {
	d, err := ParseSinceDuration("30d")
	if err != nil || d != 30*24*time.Hour {
		t.Fatalf("ParseSinceDuration(30d) = %v, %v", d, err)
	}
	d, err = ParseSinceDuration("all")
	if err != nil || d != 0 {
		t.Fatalf("ParseSinceDuration(all) = %v, %v", d, err)
	}
	if _, err := ParseSinceDuration("-5d"); err == nil {
		t.Fatal("expected error for negative duration")
	}
}
