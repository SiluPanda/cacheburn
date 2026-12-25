package demo

import (
	"bytes"
	"context"
	"embed"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/SiluPanda/cacheburn/internal/analyzer"
	"github.com/SiluPanda/cacheburn/internal/parser"
	"github.com/SiluPanda/cacheburn/internal/pricing"
	"github.com/SiluPanda/cacheburn/internal/proxy"
)

//go:embed fixtures/*.jsonl
var fixturesFS embed.FS

// Result holds both the embedded 30-day multi-agent report and the live loopback trace events.
type Result struct {
	Report         *analyzer.Report
	TraceEvents    []proxy.TraceEvent
	TotalElapsedMs float64
}

// Run executes the instant zero-setup demo:
//  1. Scans embedded 100% synthetic Claude Code, Codex CLI, and OpenCode sessions.
//  2. Spins up an in-process loopback cacheburn trace proxy and replays 3 real
//     HTTP POST /v1/messages requests demonstrating a clean append and a live
//     byte-exact tools[4] reorder prefix break at byte 4,812.
func Run(table *pricing.Table, shareMode bool) (*Result, error) {
	start := time.Now()
	if table == nil {
		table = pricing.DefaultTable()
	}

	// Deterministic reference clock matching the embedded synthetic 30-day window.
	demoNow := time.Date(2026, 12, 25, 12, 0, 0, 0, time.UTC)
	scan, err := parser.ParseFS(fixturesFS, parser.AgentAll, 30*24*time.Hour, demoNow)
	if err != nil {
		return nil, fmt.Errorf("parse embedded demo fixtures: %w", err)
	}

	cfg := analyzer.DefaultConfig()
	cfg.ShareMode = shareMode
	rep := analyzer.Analyze(scan, table, cfg)

	traces, err := runLoopbackTraceDemo()
	if err != nil {
		return nil, fmt.Errorf("run loopback trace demo: %w", err)
	}

	return &Result{
		Report:         rep,
		TraceEvents:    traces,
		TotalElapsedMs: float64(time.Since(start).Microseconds()) / 1000.0,
	}, nil
}

func runLoopbackTraceDemo() ([]proxy.TraceEvent, error) {
	// 1. Minimal mock Anthropic upstream bound strictly to 127.0.0.1:0.
	upLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, err
	}
	upSrv := &http.Server{
		Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = io.Copy(io.Discard, r.Body)
			_ = r.Body.Close()
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"id":"msg_demo","type":"message","role":"assistant","model":"claude-sonnet-4-6","content":[{"type":"text","text":"ok"}]}`))
		}),
	}
	go func() { _ = upSrv.Serve(upLn) }()
	defer func() {
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		_ = upSrv.Shutdown(ctx)
	}()

	var mu sync.Mutex
	var events []proxy.TraceEvent
	doneCh := make(chan struct{}, 3)

	pSrv, err := proxy.New(proxy.Config{
		ListenAddr: "127.0.0.1:0",
		Upstream:   "http://" + upLn.Addr().String(),
		OnEvent: func(ev proxy.TraceEvent) {
			mu.Lock()
			events = append(events, ev)
			mu.Unlock()
			doneCh <- struct{}{}
		},
	})
	if err != nil {
		return nil, err
	}
	proxyAddr, err := pSrv.Start()
	if err != nil {
		return nil, err
	}
	defer func() {
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		_ = pSrv.Shutdown(ctx)
	}()

	req1, req2, req3 := buildDemoPayloads()
	client := &http.Client{Timeout: 5 * time.Second}
	endpoint := "http://" + proxyAddr + "/v1/messages"

	for _, body := range [][]byte{req1, req2, req3} {
		req, err := http.NewRequest(http.MethodPost, endpoint, bytes.NewReader(body))
		if err != nil {
			return nil, err
		}
		req.Header.Set("Content-Type", "application/json")
		resp, err := client.Do(req)
		if err != nil {
			return nil, err
		}
		_, _ = io.Copy(io.Discard, resp.Body)
		_ = resp.Body.Close()
		<-doneCh
	}

	mu.Lock()
	defer mu.Unlock()
	out := make([]proxy.TraceEvent, len(events))
	copy(out, events)
	return out, nil
}

type demoTool struct {
	Name        string         `json:"name"`
	Description string         `json:"description"`
	InputSchema map[string]any `json:"input_schema"`
}

type demoMessage struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

type demoPayload struct {
	Model     string        `json:"model"`
	MaxTokens int           `json:"max_tokens"`
	System    []any         `json:"system"`
	Tools     []demoTool    `json:"tools"`
	Messages  []demoMessage `json:"messages"`
}

// buildDemoPayloads builds 3 realistic synthetic /v1/messages requests where
// request 2 appends cleanly (PREFIX_INTACT) and request 3 reorders tools[4] and
// tools[5] at exact wire byte offset 4,812 (PREFIX_BUSTED).
func buildDemoPayloads() ([]byte, []byte, []byte) {
	baseTools := []demoTool{
		{
			Name:        "read_file",
			Description: "Read a UTF-8 file from the synthetic workspace directory with optional start and end line bounds.",
			InputSchema: map[string]any{"type": "object", "properties": map[string]any{"path": map[string]any{"type": "string"}}},
		},
		{
			Name:        "edit_file",
			Description: "Apply a targeted string replacement to an existing source file in demo-repo.",
			InputSchema: map[string]any{"type": "object", "properties": map[string]any{"path": map[string]any{"type": "string"}, "target": map[string]any{"type": "string"}}},
		},
		{
			Name:        "run_tests",
			Description: "Execute unit tests for a Go or TypeScript package inside the sandboxed test runner.",
			InputSchema: map[string]any{"type": "object", "properties": map[string]any{"pkg": map[string]any{"type": "string"}}},
		},
		{
			Name:        "git_diff",
			Description: "Inspect staged or working-tree unified diffs for billing-api without modifying git history.",
			InputSchema: map[string]any{"type": "object", "properties": map[string]any{"staged": map[string]any{"type": "boolean"}}},
		},
		{
			Name:        "github_search",
			Description: "Search synthetic repository issues and pull requests by keyword or label filter.",
			InputSchema: map[string]any{"type": "object", "properties": map[string]any{"query": map[string]any{"type": "string"}}},
		},
		{
			Name:        "slack_post",
			Description: "Format a release summary message for a synthetic team channel preview.",
			InputSchema: map[string]any{"type": "object", "properties": map[string]any{"channel": map[string]any{"type": "string"}}},
		},
	}

	reorderedTools := make([]demoTool, len(baseTools))
	copy(reorderedTools, baseTools)
	reorderedTools[4], reorderedTools[5] = reorderedTools[5], reorderedTools[4]

	msgs1 := []demoMessage{
		{Role: "user", Content: "Trace why billing-api retry tests flake under concurrent invoice webhooks."},
		{Role: "assistant", Content: "Inspecting internal/webhooks/retry.go and idempotency store locking in billing-api. " + strings.Repeat("Reviewed handler state transition and backoff schedule for synthetic invoice event replay. ", 48)},
		{Role: "user", Content: "Check whether the exponential backoff jitter interacts with the 30s dedupe TTL window."},
		{Role: "assistant", Content: "Found race condition: dedupe key expires before the third retry when jitter exceeds 12s. " + strings.Repeat("Checked transaction isolation level and synthetic retry queue consumer metrics across worker pools. ", 52)},
		{Role: "user", Content: "Draft a fix extending the idempotency lease and add deterministic clock injection."},
		{Role: "assistant", Content: "Updated WebhookStore.Reserve to extend lease duration to 120s and injected a Clock interface for tests. " + strings.Repeat("Verified synthetic webhook fixtures cover duplicate delivery, partial outage recovery, and timeout bounds. ", 54)},
	}
	msgs2 := append(append([]demoMessage{}, msgs1...),
		demoMessage{Role: "user", Content: "Add a regression test covering duplicate delivery within the retry window."},
		demoMessage{Role: "assistant", Content: "Added TestWebhookDuplicateRetryWindow in internal/webhooks/retry_test.go and ran go test -race."},
	)
	msgs3 := append(append([]demoMessage{}, msgs2...),
		demoMessage{Role: "user", Content: "Verify the benchmark latency stays under 50ms."},
	)

	// Compute deterministic system prompt padding so tools[4].name diverges
	// at exact wire byte offset 4,812 when tools[4] and tools[5] swap order.
	baseSys := "You are a synthetic coding assistant operating on demo-repo and billing-api. Follow repository style rules, keep edits focused, and verify all tests pass before finishing. "
	const ruleChunk = "Rule: preserve deterministic tool ordering. "
	makePayload := func(padLen int, tools []demoTool, msgs []demoMessage) []byte {
		sysText := baseSys + strings.Repeat(ruleChunk, padLen/len(ruleChunk)) + strings.Repeat(" ", padLen%len(ruleChunk))
		p := demoPayload{
			Model:     "claude-sonnet-4-6",
			MaxTokens: 4096,
			System: []any{
				map[string]any{
					"type":          "text",
					"text":          sysText,
					"cache_control": map[string]string{"type": "ephemeral"},
				},
			},
			Tools:    tools,
			Messages: msgs,
		}
		raw, _ := json.Marshal(p)
		return raw
	}

	// Measure base diff byte offset with padLen=0, then pad to hit 4,812 exactly.
	probeA := makePayload(0, baseTools, msgs2)
	probeB := makePayload(0, reorderedTools, msgs3)
	baseOff := 0
	for baseOff < len(probeA) && baseOff < len(probeB) && probeA[baseOff] == probeB[baseOff] {
		baseOff++
	}
	const targetOffset = 4812
	padLen := targetOffset - baseOff
	if padLen < 0 {
		padLen = 0
	}

	return makePayload(padLen, baseTools, msgs1),
		makePayload(padLen, baseTools, msgs2),
		makePayload(padLen, reorderedTools, msgs3)
}
