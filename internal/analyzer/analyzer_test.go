package analyzer

import (
	"math"
	"strings"
	"testing"
	"time"

	"github.com/SiluPanda/cacheburn/internal/parser"
	"github.com/SiluPanda/cacheburn/internal/pricing"
)

func TestAnalyzeAllFourRootCausesAndExactDollars(t *testing.T) {
	t0 := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)

	// Claude Sonnet 4.6 rates: Input $3.00, Write5m $3.75, Read $0.30 per MTok.
	// Delta write->read = $3.45/MTok; Delta uncached->read = $2.70/MTok.
	scan := &parser.ScanResult{
		FilesScanned: 1,
		Sessions: []parser.Session{
			{
				ID:         "sess-secret-client-99",
				Agent:      parser.AgentClaude,
				Project:    "private-billing-repo",
				SourceFile: "/home/dev/.claude/projects/private-billing-repo/sess.jsonl",
				Turns: []parser.Turn{
					// Turn 0: Cold start (normal warmup, 0 avoidable waste)
					{
						SessionID:           "sess-secret-client-99",
						Agent:               parser.AgentClaude,
						Project:             "private-billing-repo",
						Model:               "claude-sonnet-4-6",
						Timestamp:           t0,
						InputTokens:         500,
						CacheCreationTokens: 100_000,
						CacheReadTokens:     0,
					},
					// Turn 1: Healthy warm hit 30s later (0 avoidable waste)
					{
						SessionID:           "sess-secret-client-99",
						Agent:               parser.AgentClaude,
						Project:             "private-billing-repo",
						Model:               "claude-sonnet-4-6",
						Timestamp:           t0.Add(30 * time.Second),
						InputTokens:         300,
						CacheCreationTokens: 1_000,
						CacheReadTokens:     100_000,
					},
					// Turn 2: TTL_IDLE_CLIFF (400s gap > 300s, reloads 101,000 tokens -> 101k * $3.45/1M = $0.34845)
					{
						SessionID:           "sess-secret-client-99",
						Agent:               parser.AgentClaude,
						Project:             "private-billing-repo",
						Model:               "claude-sonnet-4-6",
						Timestamp:           t0.Add(430 * time.Second),
						InputTokens:         300,
						CacheCreationTokens: 102_000,
						CacheReadTokens:     0,
					},
					// Turn 3: MID_SESSION_PREFIX_BUST (60s gap <= 300s, cache_read drops from 102k to 12k -> 90k reloaded -> 90k * $3.45/1M = $0.3105)
					{
						SessionID:           "sess-secret-client-99",
						Agent:               parser.AgentClaude,
						Project:             "private-billing-repo",
						Model:               "claude-sonnet-4-6",
						Timestamp:           t0.Add(490 * time.Second),
						InputTokens:         300,
						CacheCreationTokens: 90_000,
						CacheReadTokens:     12_000,
					},
					// Turn 4: COMPACTION_RELOAD (explicit compaction + >40% drop, rewrites 40k -> 40k * $3.45/1M = $0.138)
					{
						SessionID:             "sess-secret-client-99",
						Agent:                 parser.AgentClaude,
						Project:               "private-billing-repo",
						Model:                 "claude-sonnet-4-6",
						Timestamp:             t0.Add(530 * time.Second),
						InputTokens:           200,
						CacheCreationTokens:   40_000,
						CacheReadTokens:       0,
						HasExplicitCompaction: true,
					},
					// Turn 5: UNCACHED_LARGE_TURN (20k input, 0 cache read, 0 cache write -> 20k * $2.70/1M = $0.054)
					{
						SessionID:           "sess-secret-client-99",
						Agent:               parser.AgentClaude,
						Project:             "private-billing-repo",
						Model:               "claude-sonnet-4-6",
						Timestamp:           t0.Add(560 * time.Second),
						InputTokens:         20_000,
						CacheCreationTokens: 0,
						CacheReadTokens:     0,
					},
				},
			},
		},
	}

	rep := Analyze(scan, pricing.DefaultTable(), DefaultConfig())
	if rep.TotalMissEvents != 4 {
		t.Fatalf("TotalMissEvents = %d, want 4", rep.TotalMissEvents)
	}

	byCause := map[RootCause]CauseSummary{}
	for _, c := range rep.Causes {
		byCause[c.Cause] = c
	}

	checkUSD := func(cause RootCause, want float64) {
		got := byCause[cause].WasteUSD
		if math.Abs(got-want) > 1e-6 {
			t.Errorf("%s waste = %.6f, want %.6f", cause, got, want)
		}
		if byCause[cause].Events != 1 {
			t.Errorf("%s events = %d, want 1", cause, byCause[cause].Events)
		}
	}
	checkUSD(CauseTTLIdleCliff, 0.34845)
	checkUSD(CauseMidSessionPrefixBust, 0.3105)
	checkUSD(CauseCompactionReload, 0.138)
	checkUSD(CauseUncachedLargeTurn, 0.054)

	// Verify descending dollar ranking
	for i := 1; i < len(rep.Causes); i++ {
		if rep.Causes[i].WasteUSD > rep.Causes[i-1].WasteUSD {
			t.Errorf("causes not sorted descending by USD: %+v", rep.Causes)
		}
	}

	// Verify --share redaction strips private project name & session ID
	shareCfg := DefaultConfig()
	shareCfg.ShareMode = true
	shared := Analyze(scan, pricing.DefaultTable(), shareCfg)
	if !shared.Redacted {
		t.Fatal("expected shared.Redacted=true")
	}
	for _, s := range shared.TopSessions {
		if strings.Contains(s.Project, "private-billing-repo") || strings.Contains(s.SessionID, "sess-secret-client") {
			t.Errorf("--share leaked unredacted identity: %+v", s)
		}
	}
	for _, ev := range shared.Events {
		if strings.Contains(ev.SessionID, "sess-secret-client") {
			t.Errorf("--share leaked session ID in event: %+v", ev)
		}
	}
}

func TestCodexColdStartNotFalsePositive(t *testing.T) {
	t0 := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)
	scan := &parser.ScanResult{
		Sessions: []parser.Session{
			{
				ID:      "codex-1",
				Agent:   parser.AgentCodex,
				Project: "demo-repo",
				Turns: []parser.Turn{
					// Turn 0: OpenAI implicit cache warmup (should NOT count as UNCACHED_LARGE_TURN)
					{
						SessionID:   "codex-1",
						Agent:       parser.AgentCodex,
						Model:       "gpt-5.2-codex",
						Timestamp:   t0,
						InputTokens: 30_000,
					},
					// Turn 1: Warm hit
					{
						SessionID:       "codex-1",
						Agent:           parser.AgentCodex,
						Model:           "gpt-5.2-codex",
						Timestamp:       t0.Add(30 * time.Second),
						InputTokens:     2_000,
						CacheReadTokens: 29_000,
					},
				},
			},
		},
	}

	rep := Analyze(scan, pricing.DefaultTable(), DefaultConfig())
	if rep.TotalMissEvents != 0 || rep.AvoidableWasteUSD != 0 {
		t.Fatalf("expected 0 misses on healthy Codex warmup+hit, got events=%d waste=%.4f", rep.TotalMissEvents, rep.AvoidableWasteUSD)
	}
}
