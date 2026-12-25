package report

import (
	"encoding/json"
	"fmt"
	"io"
	"math"
	"strings"

	"github.com/SiluPanda/cacheburn/internal/analyzer"
	"github.com/SiluPanda/cacheburn/internal/pricing"
	"github.com/SiluPanda/cacheburn/internal/proxy"
)

// Format controls CLI output format.
type Format string

const (
	FormatText     Format = "text"
	FormatJSON     Format = "json"
	FormatMarkdown Format = "markdown"
)

// ParseFormat validates --format values.
func ParseFormat(raw string) (Format, error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "", "text", "table":
		return FormatText, nil
	case "json":
		return FormatJSON, nil
	case "md", "markdown":
		return FormatMarkdown, nil
	default:
		return "", fmt.Errorf("unsupported format %q (expected: text, json, markdown)", raw)
	}
}

type palette struct {
	reset  string
	bold   string
	dim    string
	red    string
	green  string
	yellow string
	cyan   string
	orange string
}

func newPalette(color bool) palette {
	if !color {
		return palette{}
	}
	return palette{
		reset:  "\033[0m",
		bold:   "\033[1m",
		dim:    "\033[2m",
		red:    "\033[38;5;203m",
		green:  "\033[38;5;78m",
		yellow: "\033[38;5;221m",
		cyan:   "\033[38;5;81m",
		orange: "\033[38;5;209m",
	}
}

// RenderReport writes an analyzer.Report in text, JSON, or Markdown format.
func RenderReport(w io.Writer, rep *analyzer.Report, format Format, color bool) error {
	switch format {
	case FormatJSON:
		enc := json.NewEncoder(w)
		enc.SetIndent("", "  ")
		return enc.Encode(rep)
	case FormatMarkdown:
		return renderMarkdown(w, rep)
	default:
		return renderText(w, rep, color)
	}
}

// RenderDemoBundle writes both the scan report and loopback trace events for `cacheburn demo`.
func RenderDemoBundle(w io.Writer, rep *analyzer.Report, traces []proxy.TraceEvent, totalMs float64, format Format, color bool) error {
	if format == FormatJSON {
		payload := struct {
			Mode          string             `json:"mode"`
			TotalElapsedMs float64           `json:"total_elapsed_ms"`
			Scan          *analyzer.Report   `json:"scan"`
			TraceDemo     []proxy.TraceEvent `json:"trace_demo"`
		}{
			Mode:          "demo_synthetic",
			TotalElapsedMs: math.Round(totalMs*100) / 100,
			Scan:          rep,
			TraceDemo:     traces,
		}
		enc := json.NewEncoder(w)
		enc.SetIndent("", "  ")
		return enc.Encode(payload)
	}

	if format == FormatMarkdown {
		if err := renderMarkdown(w, rep); err != nil {
			return err
		}
		fmt.Fprintln(w, "\n### Live Prefix-Diff Proxy Demo (Loopback)")
		fmt.Fprintln(w)
		fmt.Fprintln(w, "| Req | Endpoint | Status | Byte Offset | JSON Path | Detail |")
		fmt.Fprintln(w, "|---:|---|---|---:|---|---|")
		for _, ev := range traces {
			offsetStr := "-"
			pathStr := "-"
			if ev.Diff.Status == proxy.StatusPrefixBusted {
				offsetStr = formatInt(int64(ev.Diff.ByteOffset))
				pathStr = "`" + ev.Diff.JSONPath + "`"
			}
			fmt.Fprintf(w, "| #%d | `%s %s` | **%s** | %s | %s | %s |\n",
				ev.Seq, ev.Method, ev.Path, ev.Diff.Status, offsetStr, pathStr, ev.Diff.Summary)
		}
		fmt.Fprintf(w, "\nCompleted synthetic demo + loopback trace in %.1fms.\n", totalMs)
		return nil
	}

	p := newPalette(color)
	fmt.Fprintf(w, "%s%scacheburn demo%s %s(synthetic multi-agent fixtures + in-process loopback proxy; zero real user logs read)%s\n\n",
		p.bold, p.cyan, p.reset, p.dim, p.reset)
	if err := renderText(w, rep, color); err != nil {
		return err
	}

	fmt.Fprintf(w, "\n%s%sLIVE PREFIX-DIFF PROXY DEMO (127.0.0.1 loopback)%s\n", p.bold, p.cyan, p.reset)
	for _, ev := range traces {
		RenderTraceEvent(w, ev, FormatText, color)
	}
	fmt.Fprintf(w, "%sDemo completed in %.1fms. Run 'cacheburn' to scan your local logs (read-only, zero API keys).%s\n",
		p.dim, totalMs, p.reset)
	return nil
}

// RenderTraceEvent prints a single live prefix-diff proxy event.
func RenderTraceEvent(w io.Writer, ev proxy.TraceEvent, format Format, color bool) {
	if format == FormatJSON {
		raw, _ := json.Marshal(ev)
		fmt.Fprintln(w, string(raw))
		return
	}
	p := newPalette(color)
	badgeColor := p.cyan
	badgeText := string(ev.Diff.Status)
	switch ev.Diff.Status {
	case proxy.StatusPrefixIntact, proxy.StatusIdentical:
		badgeColor = p.green
		badgeText = "PREFIX INTACT"
	case proxy.StatusPrefixBusted:
		badgeColor = p.red
		badgeText = "PREFIX BUSTED"
	case proxy.StatusBaseline:
		badgeColor = p.cyan
		badgeText = "BASELINE"
	}

	modelPart := ""
	if ev.Model != "" {
		modelPart = " " + ev.Model
	}
	fmt.Fprintf(w, "  %s#%d%s %-4s %-18s%s %s[%s]%s %s(%s, %.1fms)%s\n",
		p.bold, ev.Seq, p.reset,
		ev.Method, ev.Path, modelPart,
		badgeColor+p.bold, badgeText, p.reset,
		p.dim, formatBytes(ev.Diff.CurrBytes), ev.LatencyMs, p.reset,
	)

	if ev.Diff.Status == proxy.StatusPrefixBusted {
		fmt.Fprintf(w, "     %sBreak:%s   byte %s%s%s at JSON path %s%s%s  (%s)\n",
			p.bold, p.reset,
			p.red+p.bold, formatInt(int64(ev.Diff.ByteOffset)), p.reset,
			p.yellow+p.bold, ev.Diff.JSONPath, p.reset,
			ev.Diff.Reason,
		)
		fmt.Fprintf(w, "     %sImpact:%s  %.1f%% prefix retained | ~%s cached tokens invalidated\n",
			p.bold, p.reset,
			ev.Diff.RetainedPct, formatInt(int64(ev.Diff.EstInvalidatedTokens)),
		)
		if ev.Diff.PrevSnippet != "" || ev.Diff.CurrSnippet != "" {
			fmt.Fprintf(w, "     %s- prev:%s  %s\n", p.red, p.reset, ev.Diff.PrevSnippet)
			fmt.Fprintf(w, "     %s+ curr:%s  %s\n", p.green, p.reset, ev.Diff.CurrSnippet)
		}
	} else {
		fmt.Fprintf(w, "     %s%s%s\n", p.dim, ev.Diff.Summary, p.reset)
	}
}

// RenderPricingTable prints the transparent public pricing rates used by cacheburn.
func RenderPricingTable(w io.Writer, table *pricing.Table, format Format) error {
	models := table.All()
	if format == FormatJSON {
		enc := json.NewEncoder(w)
		enc.SetIndent("", "  ")
		return enc.Encode(models)
	}
	fmt.Fprintf(w, "%-22s %-10s %10s %12s %12s %11s %10s\n",
		"MODEL", "PROVIDER", "INPUT/1M", "WRITE5M/1M", "WRITE1H/1M", "READ/1M", "OUTPUT/1M")
	fmt.Fprintln(w, strings.Repeat("-", 93))
	for _, m := range models {
		fmt.Fprintf(w, "%-22s %-10s %10s %12s %12s %11s %10s\n",
			m.Name, m.Provider,
			formatRate(m.InputPerMTok),
			formatRate(m.CacheWrite5mPerMTok),
			formatRate(m.CacheWrite1hPerMTok),
			formatRate(m.CacheReadPerMTok),
			formatRate(m.OutputPerMTok),
		)
	}
	return nil
}

func renderText(w io.Writer, rep *analyzer.Report, color bool) error {
	p := newPalette(color)

	title := "cacheburn prompt-cache profiler"
	if rep.Redacted {
		title += " [SHARED / REDACTED]"
	}
	fmt.Fprintf(w, "%s%s%s%s\n", p.bold, p.cyan, title, p.reset)

	window := "no timestamped turns"
	if !rep.EarliestTurn.IsZero() && !rep.LatestTurn.IsZero() {
		window = fmt.Sprintf("%s to %s",
			rep.EarliestTurn.Format("2006-01-02"),
			rep.LatestTurn.Format("2006-01-02"))
	}
	fmt.Fprintf(w, "%sScanned %d files | %d sessions | %s turns | %s | %.1fms%s\n",
		p.dim, rep.FilesScanned, rep.SessionsAnalyzed,
		formatInt(int64(rep.TurnsAnalyzed)), window, rep.ScanDurationMs, p.reset)
	if rep.Redacted {
		fmt.Fprintf(w, "%sRedacted (--share): local paths, filenames, and real project names stripped.%s\n", p.dim, p.reset)
	}

	if rep.TurnsAnalyzed == 0 {
		fmt.Fprintln(w, "\nNo coding-agent session turns found in the selected window.")
		fmt.Fprintln(w, "Tip: run 'cacheburn demo' to preview synthetic multi-agent output, or pass '--dir <path>'.")
		return nil
	}

	fmt.Fprintln(w)
	hitColor := p.green
	if rep.CacheHitRate < 50 {
		hitColor = p.red
	} else if rep.CacheHitRate < 75 {
		hitColor = p.yellow
	}

	fmt.Fprintf(w, "  %-26s %s%s%.1f%%%s  (%s read / %s total prompt tokens)\n",
		"Prompt-cache hit rate:",
		hitColor, p.bold, rep.CacheHitRate, p.reset,
		formatCompactTokens(rep.CacheReadTokens),
		formatCompactTokens(rep.TotalPromptTokens),
	)
	fmt.Fprintf(w, "  %-26s %s$%.2f%s  (cache read $%.2f | cache write $%.2f | uncached $%.2f)\n",
		"Input spend (priced):",
		p.bold, rep.TotalInputCostUSD, p.reset,
		rep.CacheReadCostUSD, rep.CacheWriteCostUSD, rep.UncachedCostUSD,
	)
	fmt.Fprintf(w, "  %-26s %s%s$%.2f%s  (%.1f%% of input spend across %d miss events)\n",
		"Avoidable cache burn:",
		p.red, p.bold, rep.AvoidableWasteUSD, p.reset,
		rep.WasteShareOfInput, rep.TotalMissEvents,
	)

	// Root causes ranked by dollars.
	fmt.Fprintf(w, "\n%s%sAVOIDABLE BURN BY ROOT CAUSE%s\n", p.bold, p.orange, p.reset)
	fmt.Fprintf(w, "  %-26s %7s %11s %10s %7s  %s\n",
		"ROOT CAUSE", "EVENTS", "RELOADED", "BURNED", "SHARE", "BAR")
	fmt.Fprintf(w, "  %s\n", strings.Repeat("-", 78))

	maxWaste := 0.0
	for _, c := range rep.Causes {
		if c.WasteUSD > maxWaste {
			maxWaste = c.WasteUSD
		}
	}
	for _, c := range rep.Causes {
		if c.Events == 0 && c.WasteUSD == 0 {
			continue
		}
		bar := renderBar(c.WasteUSD, maxWaste, 14)
		fmt.Fprintf(w, "  %-26s %7d %11s %s%10s%s %6.1f%%  %s%s%s\n",
			string(c.Cause),
			c.Events,
			formatCompactTokens(c.ReloadedTokens),
			p.red+p.bold, formatUSD(c.WasteUSD), p.reset,
			c.ShareOfWaste,
			p.orange, bar, p.reset,
		)
	}

	// Agent breakdown.
	if len(rep.Agents) > 0 {
		fmt.Fprintf(w, "\n%s%sBY AGENT%s\n", p.bold, p.cyan, p.reset)
		fmt.Fprintf(w, "  %-12s %8s %8s %9s %11s %11s\n",
			"AGENT", "SESSIONS", "TURNS", "HIT RATE", "INPUT USD", "BURNED USD")
		fmt.Fprintf(w, "  %s\n", strings.Repeat("-", 65))
		for _, a := range rep.Agents {
			fmt.Fprintf(w, "  %-12s %8d %8d %8.1f%% %11s %11s\n",
				string(a.Agent), a.Sessions, a.Turns, a.CacheHitRate,
				formatUSD(a.InputSpendUSD), formatUSD(a.WasteUSD))
		}
	}

	// Top burning sessions.
	if len(rep.TopSessions) > 0 {
		fmt.Fprintf(w, "\n%s%sTOP BURNING SESSIONS%s\n", p.bold, p.cyan, p.reset)
		fmt.Fprintf(w, "  %-16s %-9s %-15s %6s %8s %-24s %9s\n",
			"SESSION", "AGENT", "PROJECT", "TURNS", "HIT %", "TOP CAUSE", "BURNED")
		fmt.Fprintf(w, "  %s\n", strings.Repeat("-", 93))
		for _, s := range rep.TopSessions {
			fmt.Fprintf(w, "  %-16s %-9s %-15s %6d %7.1f%% %-24s %9s\n",
				truncate(s.SessionID, 16),
				string(s.Agent),
				truncate(s.Project, 15),
				s.Turns,
				s.CacheHitRate,
				string(s.TopCause),
				formatUSD(s.WasteUSD),
			)
		}
	}

	// Recommendations for active causes.
	hasRec := false
	for _, c := range rep.Causes {
		if c.Events > 0 {
			if !hasRec {
				fmt.Fprintf(w, "\n%s%sRECOMMENDATIONS%s\n", p.bold, p.green, p.reset)
				hasRec = true
			}
			fmt.Fprintf(w, "  - %s%s%s: %s\n", p.bold, c.Cause, p.reset, c.Recommendation)
		}
	}

	if len(rep.UnknownModels) > 0 {
		fmt.Fprintf(w, "\n%sNote: unpriced model(s) excluded from USD totals: %s (override via --pricing <file.json>)%s\n",
			p.yellow, strings.Join(rep.UnknownModels, ", "), p.reset)
	}
	return nil
}

func renderMarkdown(w io.Writer, rep *analyzer.Report) error {
	fmt.Fprintln(w, "## cacheburn Prompt-Cache Report")
	fmt.Fprintln(w)
	if rep.Redacted {
		fmt.Fprintln(w, "_Redacted (`--share`): local paths and project names stripped._")
		fmt.Fprintln(w)
	}
	fmt.Fprintf(w, "- **Scanned:** %d files, %d sessions, %s turns (%.1fms)\n",
		rep.FilesScanned, rep.SessionsAnalyzed, formatInt(int64(rep.TurnsAnalyzed)), rep.ScanDurationMs)
	fmt.Fprintf(w, "- **Prompt-cache hit rate:** %.1f%% (%s read / %s total prompt tokens)\n",
		rep.CacheHitRate, formatCompactTokens(rep.CacheReadTokens), formatCompactTokens(rep.TotalPromptTokens))
	fmt.Fprintf(w, "- **Input spend:** $%.2f (cache read $%.2f, cache write $%.2f, uncached $%.2f)\n",
		rep.TotalInputCostUSD, rep.CacheReadCostUSD, rep.CacheWriteCostUSD, rep.UncachedCostUSD)
	fmt.Fprintf(w, "- **Avoidable cache burn:** **$%.2f** (%.1f%% of input spend across %d events)\n",
		rep.AvoidableWasteUSD, rep.WasteShareOfInput, rep.TotalMissEvents)

	fmt.Fprintln(w, "\n### Avoidable Burn by Root Cause")
	fmt.Fprintln(w)
	fmt.Fprintln(w, "| Root Cause | Events | Reloaded Tokens | Burned USD | Share |")
	fmt.Fprintln(w, "|---|---:|---:|---:|---:|")
	for _, c := range rep.Causes {
		if c.Events == 0 && c.WasteUSD == 0 {
			continue
		}
		fmt.Fprintf(w, "| `%s` | %d | %s | $%.2f | %.1f%% |\n",
			c.Cause, c.Events, formatCompactTokens(c.ReloadedTokens), c.WasteUSD, c.ShareOfWaste)
	}

	if len(rep.Agents) > 0 {
		fmt.Fprintln(w, "\n### Breakdown by Agent")
		fmt.Fprintln(w)
		fmt.Fprintln(w, "| Agent | Sessions | Turns | Cache Hit Rate | Input Spend | Avoidable Burn |")
		fmt.Fprintln(w, "|---|---:|---:|---:|---:|---:|")
		for _, a := range rep.Agents {
			fmt.Fprintf(w, "| `%s` | %d | %d | %.1f%% | $%.2f | $%.2f |\n",
				a.Agent, a.Sessions, a.Turns, a.CacheHitRate, a.InputSpendUSD, a.WasteUSD)
		}
	}

	fmt.Fprintln(w, "\n### Recommendations")
	fmt.Fprintln(w)
	for _, c := range rep.Causes {
		if c.Events > 0 {
			fmt.Fprintf(w, "- **`%s`**: %s\n", c.Cause, c.Recommendation)
		}
	}
	return nil
}

func renderBar(val, maxVal float64, width int) string {
	if maxVal <= 0 || val <= 0 {
		return strings.Repeat(".", width)
	}
	filled := int(math.Round((val / maxVal) * float64(width)))
	if filled < 1 {
		filled = 1
	}
	if filled > width {
		filled = width
	}
	return strings.Repeat("#", filled) + strings.Repeat(".", width-filled)
}

func formatUSD(v float64) string {
	return fmt.Sprintf("$%.2f", v)
}

func formatRate(v float64) string {
	if v < 1.0 && math.Mod(v*100, 1) != 0 {
		return fmt.Sprintf("$%.3f", v)
	}
	return fmt.Sprintf("$%.2f", v)
}

func formatCompactTokens(n int64) string {
	abs := float64(n)
	switch {
	case abs >= 1_000_000_000:
		return fmt.Sprintf("%.2fB", abs/1_000_000_000)
	case abs >= 1_000_000:
		return fmt.Sprintf("%.2fM", abs/1_000_000)
	case abs >= 1_000:
		return fmt.Sprintf("%.1fK", abs/1_000)
	default:
		return fmt.Sprintf("%d", n)
	}
}

func formatInt(n int64) string {
	s := fmt.Sprintf("%d", n)
	if len(s) <= 3 {
		return s
	}
	var b strings.Builder
	rem := len(s) % 3
	if rem > 0 {
		b.WriteString(s[:rem])
		if len(s) > rem {
			b.WriteByte(',')
		}
	}
	for i := rem; i < len(s); i += 3 {
		if i > rem {
			b.WriteByte(',')
		}
		b.WriteString(s[i : i+3])
	}
	return b.String()
}

func formatBytes(n int) string {
	if n >= 1024*1024 {
		return fmt.Sprintf("%.2f MiB", float64(n)/(1024*1024))
	}
	if n >= 1024 {
		return fmt.Sprintf("%.1f KiB", float64(n)/1024)
	}
	return fmt.Sprintf("%d B", n)
}

func truncate(s string, maxLen int) string {
	if len(s) <= maxLen {
		return s
	}
	if maxLen <= 3 {
		return s[:maxLen]
	}
	return s[:maxLen-3] + "..."
}
