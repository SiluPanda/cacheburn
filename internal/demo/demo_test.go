package demo

import (
	"testing"

	"github.com/SiluPanda/cacheburn/internal/proxy"
)

func TestDemoRunProducesAllCausesAndExactByteBreak(t *testing.T) {
	res, err := Run(nil, false)
	if err != nil {
		t.Fatalf("demo.Run failed: %v", err)
	}
	if res.TotalElapsedMs >= 150.0 {
		t.Errorf("demo took %.1fms, expected < 150ms", res.TotalElapsedMs)
	}
	if res.Report.SessionsAnalyzed != 15 || res.Report.TurnsAnalyzed != 424 {
		t.Errorf("unexpected demo counts: sessions=%d turns=%d", res.Report.SessionsAnalyzed, res.Report.TurnsAnalyzed)
	}
	activeCauses := 0
	for _, c := range res.Report.Causes {
		if c.Events > 0 {
			activeCauses++
		}
	}
	if activeCauses != 4 {
		t.Errorf("expected all 4 root causes represented in demo, got %d", activeCauses)
	}
	if len(res.TraceEvents) != 3 {
		t.Fatalf("expected 3 loopback trace events, got %d", len(res.TraceEvents))
	}
	ev3 := res.TraceEvents[2].Diff
	if ev3.Status != proxy.StatusPrefixBusted || ev3.ByteOffset != 4812 || ev3.JSONPath != "tools[4].name" || ev3.Reason != proxy.ReasonToolListReorder {
		t.Fatalf("unexpected trace event #3 diff: %+v", ev3)
	}
}
