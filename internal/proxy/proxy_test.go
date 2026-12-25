package proxy

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestDiffPrefixScenarios(t *testing.T) {
	req1 := []byte(`{"model":"claude-sonnet-4-6","system":[{"type":"text","text":"Static prompt for demo-repo"}],"tools":[{"name":"read_file","description":"Read file"},{"name":"github_search","description":"Search issues"},{"name":"slack_post","description":"Post msg"}],"messages":[{"role":"user","content":"Hello"}]}`)

	// 1. Baseline
	d0 := DiffPrefix(nil, req1)
	if d0.Status != StatusBaseline {
		t.Fatalf("expected BASELINE, got %s", d0.Status)
	}

	// 2. Clean append (PREFIX_INTACT)
	req2 := []byte(`{"model":"claude-sonnet-4-6","system":[{"type":"text","text":"Static prompt for demo-repo"}],"tools":[{"name":"read_file","description":"Read file"},{"name":"github_search","description":"Search issues"},{"name":"slack_post","description":"Post msg"}],"messages":[{"role":"user","content":"Hello"},{"role":"assistant","content":"Hi"},{"role":"user","content":"Check tests"}]}`)
	d1 := DiffPrefix(req1, req2)
	if d1.Status != StatusPrefixIntact || d1.AppendedMessages != 2 || d1.RetainedPct != 100.0 {
		t.Fatalf("expected clean append PREFIX_INTACT (+2), got %+v", d1)
	}

	// 3. Tool reorder (TOOL_LIST_REORDER)
	req3 := []byte(`{"model":"claude-sonnet-4-6","system":[{"type":"text","text":"Static prompt for demo-repo"}],"tools":[{"name":"read_file","description":"Read file"},{"name":"slack_post","description":"Post msg"},{"name":"github_search","description":"Search issues"}],"messages":[{"role":"user","content":"Hello"},{"role":"assistant","content":"Hi"},{"role":"user","content":"Check tests"}]}`)
	d2 := DiffPrefix(req2, req3)
	if d2.Status != StatusPrefixBusted || d2.Reason != ReasonToolListReorder {
		t.Fatalf("expected PREFIX_BUSTED / TOOL_LIST_REORDER, got %+v", d2)
	}
	if d2.JSONPath != "tools[1].name" {
		t.Errorf("JSONPath = %q, want tools[1].name", d2.JSONPath)
	}
	if req2[d2.ByteOffset] == req3[d2.ByteOffset] {
		t.Errorf("ByteOffset %d points to identical bytes", d2.ByteOffset)
	}

	// 4. Dynamic system timestamp drift
	tsA := []byte(`{"model":"claude-sonnet-4-6","system":[{"type":"text","text":"Current time: 2026-12-25T10:00:01Z"}],"messages":[{"role":"user","content":"Hi"}]}`)
	tsB := []byte(`{"model":"claude-sonnet-4-6","system":[{"type":"text","text":"Current time: 2026-12-25T10:01:02Z"}],"messages":[{"role":"user","content":"Hi"},{"role":"assistant","content":"Ok"}]}`)
	dTS := DiffPrefix(tsA, tsB)
	if dTS.Status != StatusPrefixBusted || dTS.Reason != ReasonSystemTimestampDrift || dTS.JSONPath != "system[0].text" {
		t.Fatalf("expected SYSTEM_TIMESTAMP_DRIFT at system[0].text, got %+v", dTS)
	}

	// 5. Secret redaction in snippets
	secA := []byte(`{"model":"gpt-5.2","messages":[{"role":"system","content":"token Bearer abcdefghijklmnop123456"}]}`)
	secB := []byte(`{"model":"gpt-5.2","messages":[{"role":"system","content":"token Bearer zzzzzzzzzzzzzzzz999999"}]}`)
	dSec := DiffPrefix(secA, secB)
	if strings.Contains(dSec.PrevSnippet, "abcdefghijklmnop") || strings.Contains(dSec.CurrSnippet, "zzzzzzzzzzzzzzzz") {
		t.Errorf("snippet leaked bearer token: prev=%q curr=%q", dSec.PrevSnippet, dSec.CurrSnippet)
	}
}

func TestProxyLiveLoopbackAndZeroAuthLeak(t *testing.T) {
	var seenAuth string
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seenAuth = r.Header.Get("Authorization")
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		fl, _ := w.(http.Flusher)
		_, _ = io.WriteString(w, "data: {\"delta\":\"ok\"}\n\n")
		if fl != nil {
			fl.Flush()
		}
	}))
	defer upstream.Close()

	var mu sync.Mutex
	var events []TraceEvent
	done := make(chan struct{}, 2)

	srv, err := New(Config{
		ListenAddr: "127.0.0.1:0",
		Upstream:   upstream.URL,
		OnEvent: func(ev TraceEvent) {
			mu.Lock()
			events = append(events, ev)
			mu.Unlock()
			done <- struct{}{}
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	addr, err := srv.Start()
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		_ = srv.Shutdown(ctx)
	}()

	body1 := `{"model":"gpt-5.2-codex","messages":[{"role":"system","content":"You are a coding assistant."},{"role":"user","content":"Step 1"}]}`
	body2 := `{"model":"gpt-5.2-codex","messages":[{"role":"system","content":"You are a coding assistant."},{"role":"user","content":"Step 1"},{"role":"assistant","content":"Done"}]}`

	for _, b := range []string{body1, body2} {
		req, _ := http.NewRequest(http.MethodPost, "http://"+addr+"/v1/chat/completions", strings.NewReader(b))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer synthetic-test-secret-do-not-log")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		gotBody, _ := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		if !bytes.Contains(gotBody, []byte(`"delta":"ok"`)) {
			t.Fatalf("unexpected SSE body: %q", string(gotBody))
		}
		<-done
	}

	if seenAuth != "Bearer synthetic-test-secret-do-not-log" {
		t.Fatalf("proxy did not forward Authorization transparently to upstream")
	}

	mu.Lock()
	defer mu.Unlock()
	if len(events) != 2 {
		t.Fatalf("got %d trace events, want 2", len(events))
	}
	if events[0].Diff.Status != StatusBaseline || events[1].Diff.Status != StatusPrefixIntact {
		t.Fatalf("unexpected trace sequence: %+v", events)
	}
	rawJSON, _ := json.Marshal(events)
	if strings.Contains(string(rawJSON), "synthetic-test-secret") {
		t.Fatalf("Authorization header leaked into TraceEvent JSON")
	}
}

func BenchmarkDiffPrefix16KB(b *testing.B) {
	pad := strings.Repeat("Rule: keep static prefix stable for cache reuse. ", 200)
	prev := []byte(fmt.Sprintf(`{"model":"claude-sonnet-4-6","system":[{"type":"text","text":"%s"}],"tools":[{"name":"a","description":"alpha"},{"name":"b","description":"beta"}],"messages":[{"role":"user","content":"%s"}]}`, pad, strings.Repeat("message history block ", 250)))
	curr := []byte(fmt.Sprintf(`{"model":"claude-sonnet-4-6","system":[{"type":"text","text":"%s"}],"tools":[{"name":"b","description":"beta"},{"name":"a","description":"alpha"}],"messages":[{"role":"user","content":"%s"}]}`, pad, strings.Repeat("message history block ", 250)))
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		d := DiffPrefix(prev, curr)
		if d.Status != StatusPrefixBusted {
			b.Fatalf("expected bust")
		}
	}
}

func BenchmarkDiffPrefix64KB(b *testing.B) {
	pad := strings.Repeat("Rule: keep static prefix stable for cache reuse. ", 800)
	prev := []byte(fmt.Sprintf(`{"model":"claude-sonnet-4-6","system":[{"type":"text","text":"%s"}],"tools":[{"name":"a","description":"alpha"},{"name":"b","description":"beta"}],"messages":[{"role":"user","content":"%s"}]}`, pad, strings.Repeat("message history block ", 1000)))
	curr := []byte(fmt.Sprintf(`{"model":"claude-sonnet-4-6","system":[{"type":"text","text":"%s"}],"tools":[{"name":"b","description":"beta"},{"name":"a","description":"alpha"}],"messages":[{"role":"user","content":"%s"}]}`, pad, strings.Repeat("message history block ", 1000)))
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		d := DiffPrefix(prev, curr)
		if d.Status != StatusPrefixBusted {
			b.Fatalf("expected bust")
		}
	}
}
