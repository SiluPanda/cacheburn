package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/SiluPanda/cacheburn/internal/analyzer"
	"github.com/SiluPanda/cacheburn/internal/demo"
	"github.com/SiluPanda/cacheburn/internal/parser"
	"github.com/SiluPanda/cacheburn/internal/pricing"
	"github.com/SiluPanda/cacheburn/internal/proxy"
	"github.com/SiluPanda/cacheburn/internal/report"
)

// Version is set at build time via -ldflags "-X main.Version=v0.1.0".
var Version = "v0.1.0"

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}

func run(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		return runScan(nil, stdout, stderr)
	}

	cmd := args[0]
	switch cmd {
	case "scan":
		return runScan(args[1:], stdout, stderr)
	case "trace":
		return runTrace(args[1:], stdout, stderr)
	case "demo":
		return runDemo(args[1:], stdout, stderr)
	case "pricing":
		return runPricing(args[1:], stdout, stderr)
	case "version", "--version", "-v":
		fmt.Fprintf(stdout, "cacheburn %s\n", Version)
		return 0
	case "help", "--help", "-h":
		printUsage(stdout)
		return 0
	default:
		// If the user passes flags directly (`cacheburn --since 7d --share`), treat as `scan`.
		if strings.HasPrefix(cmd, "-") {
			return runScan(args, stdout, stderr)
		}
		fmt.Fprintf(stderr, "error: unknown command %q\n\n", cmd)
		printUsage(stderr)
		return 2
	}
}

func runScan(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("scan", flag.ContinueOnError)
	fs.SetOutput(stderr)

	dir := fs.String("dir", "", "Custom log directory to scan (default: auto-discover ~/.claude, ~/.codex, ~/.local/share/opencode)")
	agentStr := fs.String("agent", "all", "Filter by agent: claude, codex, opencode, or all")
	sinceStr := fs.String("since", "30d", "Time window to analyze (e.g. 30d, 7d, 24h, all)")
	formatStr := fs.String("format", "text", "Output format: text, json, or markdown")
	share := fs.Bool("share", false, "Redacted mode: strip all local file paths and anonymize project/session names")
	pricingFile := fs.String("pricing", "", "Optional JSON file with custom per-model pricing overrides")
	ttlSec := fs.Int("ttl", 300, "Cache TTL idle cliff threshold in seconds (default: 300)")
	colorMode := fs.String("color", "auto", "ANSI colors: auto, always, or never")

	if err := fs.Parse(args); err != nil {
		return 2
	}

	agent, err := parser.ParseAgentKind(*agentStr)
	if err != nil {
		fmt.Fprintf(stderr, "error: %v\n", err)
		return 2
	}
	since, err := parser.ParseSinceDuration(*sinceStr)
	if err != nil {
		fmt.Fprintf(stderr, "error: %v\n", err)
		return 2
	}
	format, err := report.ParseFormat(*formatStr)
	if err != nil {
		fmt.Fprintf(stderr, "error: %v\n", err)
		return 2
	}
	table, err := loadPricing(*pricingFile)
	if err != nil {
		fmt.Fprintf(stderr, "error: %v\n", err)
		return 2
	}

	scanRes, err := parser.DiscoverAndParse(parser.ScanOptions{
		Dir:   *dir,
		Agent: agent,
		Since: since,
	})
	if err != nil {
		fmt.Fprintf(stderr, "error: %v\n", err)
		return 1
	}

	cfg := analyzer.DefaultConfig()
	cfg.TTLSeconds = *ttlSec
	cfg.ShareMode = *share
	rep := analyzer.Analyze(scanRes, table, cfg)

	if err := report.RenderReport(stdout, rep, format, useColor(*colorMode, stdout)); err != nil {
		fmt.Fprintf(stderr, "error: %v\n", err)
		return 1
	}
	return 0
}

func runDemo(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("demo", flag.ContinueOnError)
	fs.SetOutput(stderr)

	formatStr := fs.String("format", "text", "Output format: text, json, or markdown")
	share := fs.Bool("share", false, "Redact synthetic project and session names")
	pricingFile := fs.String("pricing", "", "Optional JSON file with custom pricing overrides")
	colorMode := fs.String("color", "auto", "ANSI colors: auto, always, or never")

	if err := fs.Parse(args); err != nil {
		return 2
	}

	format, err := report.ParseFormat(*formatStr)
	if err != nil {
		fmt.Fprintf(stderr, "error: %v\n", err)
		return 2
	}
	table, err := loadPricing(*pricingFile)
	if err != nil {
		fmt.Fprintf(stderr, "error: %v\n", err)
		return 2
	}

	res, err := demo.Run(table, *share)
	if err != nil {
		fmt.Fprintf(stderr, "error: %v\n", err)
		return 1
	}

	if err := report.RenderDemoBundle(stdout, res.Report, res.TraceEvents, res.TotalElapsedMs, format, useColor(*colorMode, stdout)); err != nil {
		fmt.Fprintf(stderr, "error: %v\n", err)
		return 1
	}
	return 0
}

func runTrace(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("trace", flag.ContinueOnError)
	fs.SetOutput(stderr)

	listen := fs.String("listen", "127.0.0.1:8787", "Local listen address for the prefix-diff proxy")
	upstream := fs.String("upstream", "https://api.anthropic.com", "Upstream API base URL (Anthropic, OpenAI, or local vLLM/llama-server)")
	formatStr := fs.String("format", "text", "Event output format: text or json")
	colorMode := fs.String("color", "auto", "ANSI colors: auto, always, or never")

	if err := fs.Parse(args); err != nil {
		return 2
	}

	format, err := report.ParseFormat(*formatStr)
	if err != nil || format == report.FormatMarkdown {
		fmt.Fprintf(stderr, "error: trace supports --format text or json\n")
		return 2
	}

	color := useColor(*colorMode, stdout)
	srv, err := proxy.New(proxy.Config{
		ListenAddr: *listen,
		Upstream:   *upstream,
		OnEvent: func(ev proxy.TraceEvent) {
			report.RenderTraceEvent(stdout, ev, format, color)
		},
	})
	if err != nil {
		fmt.Fprintf(stderr, "error: %v\n", err)
		return 2
	}

	boundAddr, err := srv.Start()
	if err != nil {
		fmt.Fprintf(stderr, "error: %v\n", err)
		return 1
	}

	if format == report.FormatText {
		fmt.Fprintf(stdout, "cacheburn trace listening on http://%s -> %s\n", boundAddr, *upstream)
		fmt.Fprintln(stdout, "In-memory prefix diff only: Authorization headers, API keys, and payloads are never written to disk.")
		fmt.Fprintf(stdout, "Point your agent here (e.g. ANTHROPIC_BASE_URL=http://%s or OPENAI_BASE_URL=http://%s/v1). Press Ctrl-C to stop.\n\n", boundAddr, boundAddr)
	}

	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, os.Interrupt, syscall.SIGTERM)
	<-sigCh

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	_ = srv.Shutdown(ctx)
	return 0
}

func runPricing(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("pricing", flag.ContinueOnError)
	fs.SetOutput(stderr)

	pricingFile := fs.String("pricing", "", "Optional JSON pricing override file")
	formatStr := fs.String("format", "text", "Output format: text or json")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	format, err := report.ParseFormat(*formatStr)
	if err != nil {
		fmt.Fprintf(stderr, "error: %v\n", err)
		return 2
	}
	table, err := loadPricing(*pricingFile)
	if err != nil {
		fmt.Fprintf(stderr, "error: %v\n", err)
		return 2
	}
	if err := report.RenderPricingTable(stdout, table, format); err != nil {
		fmt.Fprintf(stderr, "error: %v\n", err)
		return 1
	}
	return 0
}

func loadPricing(path string) (*pricing.Table, error) {
	if strings.TrimSpace(path) == "" {
		return pricing.DefaultTable(), nil
	}
	return pricing.LoadOverridesFile(path)
}

func useColor(mode string, w io.Writer) bool {
	if os.Getenv("NO_COLOR") != "" {
		return false
	}
	switch strings.ToLower(strings.TrimSpace(mode)) {
	case "always":
		return true
	case "never":
		return false
	default:
		f, ok := w.(*os.File)
		if !ok {
			return false
		}
		info, err := f.Stat()
		if err != nil {
			return false
		}
		return (info.Mode() & os.ModeCharDevice) != 0
	}
}

func printUsage(w io.Writer) {
	fmt.Fprintln(w, "cacheburn - prompt-cache miss profiler and byte-exact prefix-break debugger")
	fmt.Fprintln(w)
	fmt.Fprintln(w, "Usage:")
	fmt.Fprintln(w, "  cacheburn [scan] [flags]    Scan local Claude Code, Codex CLI, and OpenCode logs (read-only)")
	fmt.Fprintln(w, "  cacheburn trace [flags]     Run local in-memory byte-exact prefix-diff reverse proxy")
	fmt.Fprintln(w, "  cacheburn demo [flags]      Run instant synthetic 30-day scan + loopback prefix-diff demo")
	fmt.Fprintln(w, "  cacheburn pricing [flags]   Print active per-model public pricing table")
	fmt.Fprintln(w, "  cacheburn version           Print version")
	fmt.Fprintln(w)
	fmt.Fprintln(w, "Scan Flags:")
	fmt.Fprintln(w, "  --dir <path>                Custom directory to scan (default: auto-discover agent logs)")
	fmt.Fprintln(w, "  --agent <name>              claude | codex | opencode | all (default: all)")
	fmt.Fprintln(w, "  --since <window>            30d | 7d | 24h | all (default: 30d)")
	fmt.Fprintln(w, "  --format <fmt>              text | json | markdown (default: text)")
	fmt.Fprintln(w, "  --share                     Redact all local file paths, project names, and session IDs")
	fmt.Fprintln(w, "  --pricing <file.json>       Override or extend built-in model pricing rates")
	fmt.Fprintln(w, "  --ttl <seconds>             Idle TTL cliff threshold in seconds (default: 300)")
	fmt.Fprintln(w)
	fmt.Fprintln(w, "Trace Flags:")
	fmt.Fprintln(w, "  --listen <addr>             Listen address (default: 127.0.0.1:8787)")
	fmt.Fprintln(w, "  --upstream <url>            Upstream API URL (default: https://api.anthropic.com)")
}
