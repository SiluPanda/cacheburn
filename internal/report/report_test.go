package report

import (
	"bytes"
	"strings"
	"testing"

	"github.com/SiluPanda/cacheburn/internal/analyzer"
	"github.com/SiluPanda/cacheburn/internal/pricing"
	"github.com/SiluPanda/cacheburn/internal/proxy"
)

func TestRenderFormatsAndPricingTable(t *testing.T) {
	rep := &analyzer.Report{
		Redacted:          true,
		FilesScanned:      3,
		SessionsAnalyzed:  2,
		TurnsAnalyzed:     10,
		TotalPromptTokens: 200_000,
		CacheReadTokens:   150_000,
		CacheHitRate:      75.0,
		TotalInputCostUSD: 1.50,
		AvoidableWasteUSD: 0.50,
		WasteShareOfInput: 33.3,
		TotalMissEvents:   2,
		Causes: []analyzer.CauseSummary{
			{
				Cause:          analyzer.CauseTTLIdleCliff,
				Events:         2,
				ReloadedTokens: 100_000,
				WasteUSD:       0.50,
				ShareOfWaste:   100.0,
				Recommendation: analyzer.RecommendationFor(analyzer.CauseTTLIdleCliff),
			},
		},
	}

	for _, fmtKind := range []Format{FormatText, FormatJSON, FormatMarkdown} {
		var buf bytes.Buffer
		if err := RenderReport(&buf, rep, fmtKind, false); err != nil {
			t.Fatalf("RenderReport(%s) failed: %v", fmtKind, err)
		}
		if !strings.Contains(buf.String(), "TTL_IDLE_CLIFF") {
			t.Errorf("RenderReport(%s) missing TTL_IDLE_CLIFF", fmtKind)
		}
	}

	var pBuf bytes.Buffer
	if err := RenderPricingTable(&pBuf, pricing.DefaultTable(), FormatText); err != nil {
		t.Fatalf("RenderPricingTable failed: %v", err)
	}
	if !strings.Contains(pBuf.String(), "claude-sonnet-4-6") || !strings.Contains(pBuf.String(), "gpt-5.2-codex") {
		t.Errorf("pricing table missing expected models")
	}

	var trBuf bytes.Buffer
	RenderTraceEvent(&trBuf, proxy.TraceEvent{
		Seq:    3,
		Method: "POST",
		Path:   "/v1/messages",
		Model:  "claude-sonnet-4-6",
		Diff: proxy.PrefixDiff{
			Status:     proxy.StatusPrefixBusted,
			Reason:     proxy.ReasonToolListReorder,
			ByteOffset: 4812,
			JSONPath:   "tools[4].name",
		},
	}, FormatText, false)
	if !strings.Contains(trBuf.String(), "4,812") || !strings.Contains(trBuf.String(), "tools[4].name") {
		t.Errorf("unexpected trace event output: %s", trBuf.String())
	}
}
