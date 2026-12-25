# cacheburn

**See why your Claude Code and Codex prompt cache keeps busting, in dollars.**

[![CI](https://github.com/SiluPanda/cacheburn/actions/workflows/ci.yml/badge.svg)](https://github.com/SiluPanda/cacheburn/actions/workflows/ci.yml)
[![Go 1.22+](https://img.shields.io/badge/Go-1.22%2B-00ADD8?logo=go&logoColor=white)](go.mod)
[![License: MIT](https://img.shields.io/badge/License-MIT-blue.svg)](LICENSE)
[![Zero Dependencies](https://img.shields.io/badge/deps-stdlib%20only-22c55e.svg)](go.mod)

<p align="center">
  <img src="docs/assets/demo.gif" alt="cacheburn demo showing avoidable prompt-cache burn by root cause and live byte-exact prefix diff at tools[4].name" width="900">
</p>

## Quick Start

```bash
# Homebrew (macOS / Linux)
brew install SiluPanda/tap/cacheburn

# Static binary installer (SHA-256 verified, zero api.github.com calls)
curl -fsSL https://raw.githubusercontent.com/SiluPanda/cacheburn/main/scripts/install.sh | sh

# Or build from source (Go 1.22+, zero dependencies)
go install github.com/SiluPanda/cacheburn/cmd/cacheburn@latest
```

**Read-only. Zero API keys. Zero telemetry. Never uploads transcripts.**

```bash
# Try it in <15ms on embedded synthetic multi-agent logs + loopback proxy (touches zero real logs)
cacheburn demo

# Scan your own last 30 days of local coding-agent logs
cacheburn

# Strip all paths, project names, and session IDs before sharing a screenshot
cacheburn --share
```

## Why Prompt Caches Silently 5x-10x Your Bill

When prompt caching hits, Anthropic charges **0.1x** base input (`$0.30/MTok` vs `$3.00/MTok` on Sonnet 4.6) and OpenAI charges **0.1x-0.25x** (`$0.175/MTok` vs `$1.75/MTok` on GPT-5.2 Codex). One 6-minute coffee break, a reordered MCP tool schema, or an injected timestamp invalidates the whole prefix and forces a full rewrite (`1.25x` on Anthropic, `1.0x` on OpenAI).

`cacheburn` reads only numeric token counters and timestamps from your existing local session logs (never decoding prompt text or secrets) and ranks every avoidable miss in dollars:

| Root Cause | Trigger Condition | Typical Culprit |
|---|---|---|
| `TTL_IDLE_CLIFF` | Consecutive turn gap > 5m (`300s`) followed by cache reload | Pausing for code review/coffee, then resuming a 70K-token session |
| `MID_SESSION_PREFIX_BUST` | Gap <= 5m, `cache_read` drops >30% while cache write or uncached input spikes | Dynamic system timestamp, MCP tool-list reorder, mid-session `CLAUDE.md` edit |
| `COMPACTION_RELOAD` | Explicit compaction marker or >40% context drop followed by fresh write | Repeated `/compact` cycles inside one marathon thread |
| `UNCACHED_LARGE_TURN` | Prompt >4,000 tokens with zero cache read and zero cache creation | Prompt caching disabled or prefix below model cache threshold |

## Supported Agents and Endpoints

| Tool / Target | Mode | Auto-Discovered Path / Protocol |
|---|---|---|
| **Claude Code** | Offline `scan` | `~/.claude/projects/**/*.jsonl` (deduplicates streaming `message.id` chunks) |
| **Codex CLI** | Offline `scan` | `~/.codex/sessions/**/*.jsonl` (handles `last_token_usage` + cumulative deltas) |
| **OpenCode** | Offline `scan` | `~/.local/share/opencode/storage/**/*.json*` and `~/.opencode/sessions/**/*.jsonl` |
| **Anthropic / OpenAI / vLLM / llama-server** | Live `trace` | Transparent HTTP reverse proxy for `/v1/messages`, `/v1/chat/completions`, `/v1/responses` |

## Safe Sharing Mode (`--share`)

Use `--share` before posting output to GitHub issues, Slack, X, or Reddit:

```bash
cacheburn scan --since 30d --share --format markdown
```

`--share` strips every local file path and replaces project names and session IDs with deterministic anonymous labels (`project-01`, `sess-01`). Even without `--share`, the parser structurally ignores all prompt text, tool arguments, and outputs.

## Byte-Exact Prefix-Diff Proxy (`cacheburn trace`)

When `MID_SESSION_PREFIX_BUST` shows up in your scan, run `cacheburn trace` locally to catch the exact JSON field mutating between turns:

```bash
# Watch Anthropic Messages API requests (or pass --upstream http://127.0.0.1:8080 for vLLM / llama-server)
cacheburn trace --listen 127.0.0.1:8787 --upstream https://api.anthropic.com

# In another terminal, route your agent through the local proxy
ANTHROPIC_BASE_URL=http://127.0.0.1:8787 claude
```

Example live output when an MCP server swaps two tools mid-session:

```text
  #1 POST /v1/messages       claude-sonnet-4-6 [BASELINE] (20.8 KiB, 0.4ms)
     First request recorded as prefix baseline
  #2 POST /v1/messages       claude-sonnet-4-6 [PREFIX INTACT] (21.0 KiB, 0.5ms)
     Prefix intact (+2 new message(s) appended)
  #3 POST /v1/messages       claude-sonnet-4-6 [PREFIX BUSTED] (21.1 KiB, 0.3ms)
     Break:   byte 4,812 at JSON path tools[4].name  (TOOL_LIST_REORDER)
     Impact:  22.4% prefix retained | ~4,168 cached tokens invalidated
     - prev:  "github_search"
     + curr:  "slack_post"
```

All diffing happens strictly in memory with SSE passthrough (`FlushInterval: -1`). `Authorization` headers, API keys, cookies, and request bodies are **never written to disk**.

## Common Flags and Custom Pricing

```bash
cacheburn scan --dir ./logs --agent claude --since 7d --format json
cacheburn scan --ttl 3600 --pricing ./custom-pricing.json
cacheburn pricing                      # Inspect built-in public per-model USD/MTok rates
```

Override or add models (such as negotiated API tiers or self-hosted GPU cost estimates) with a small JSON file passed to `--pricing`:

```json
{
  "claude-sonnet-4-6": {
    "input_per_mtok": 2.50,
    "cache_write_5m_per_mtok": 3.125,
    "cache_read_per_mtok": 0.25
  },
  "qwen3-coder-32b": {
    "provider": "local",
    "input_per_mtok": 0.20,
    "cache_write_5m_per_mtok": 0.20,
    "cache_read_per_mtok": 0.02
  }
}
```

Output formats: `--format text` (ANSI terminal summary, respects `NO_COLOR`), `--format json` (machine-readable schema for dashboards/CI), and `--format markdown` (ready for PR or issue comments).

## Benchmarks

Measured on Apple M4 (10-core, `darwin/arm64`, Go 1.26, `CGO_ENABLED=0` static binary 6.7 MiB) against a reproducible 100% synthetic 500-session (50,000-turn, 16.06 MiB JSONL) multi-agent dataset. Full methodology and raw JSON in [benchmarks/BENCHMARKS.md](benchmarks/BENCHMARKS.md) and [benchmarks/results/benchmark-v0.1.0.json](benchmarks/results/benchmark-v0.1.0.json).

| Benchmark | Measured Result |
|---|---|
| 500 sessions / 50,000 turns end-to-end CLI scan (p50 / p95) | **97.44 ms** / 101.54 ms |
| Scan throughput (at p50) | **5,131 sessions/sec** (513,114 turns/sec) |
| Peak RSS memory (median / max) | **51.52 MiB** / 53.08 MiB |
| `cacheburn demo` (embedded scan + loopback proxy, p50 / p95) | **12.69 ms** / 13.73 ms |
| `proxy.DiffPrefix` latency (16 KiB / 64 KiB JSON payload) | **53.65 us/diff** / **249.03 us/diff** |

Reproduce locally: `./benchmarks/run_benchmark.sh`.

## Pricing and Attribution Caveats

- **API list rates vs. subscriptions:** Built-in dollar figures use documented public per-million-token API pricing (`cacheburn pricing`). If you run on a fixed-price subscription (Claude Max / ChatGPT Plus), treat dollar figures as equivalent API burn and quota pressure rather than direct invoice charges, or pass `--pricing custom.json` for negotiated/local rates.
- **Conservative miss attribution:** Cold-start turn 0 cache writes and newly appended prompt tokens are excluded from avoidable burn. Only previously cached prefix tokens forced into a reload count as avoidable waste, priced at the exact rate delta (`write_rate - read_rate` or `input_rate - read_rate`).
- **Heuristic vs. exact root cause:** Offline log scans infer `TTL_IDLE_CLIFF` from the configured `--ttl` gap (default 300s) and `MID_SESSION_PREFIX_BUST` from >30% `cache_read` drops inside TTL. Use `cacheburn trace` when you need byte-exact confirmation of which JSON path mutated.
- **Log format details:** Claude Code JSONL streams emit duplicate lines per `message.id` (deduplicated automatically) and record placeholder `output_tokens` on local disk; `cacheburn` bases all cache-miss dollar math strictly on input and cache token counters. OpenCode scan supports JSON and JSONL storage files without CGO SQLite dependencies.

## Agent Skill

Coding agents can load the root [SKILL.md](SKILL.md) to run `--share`-redacted cache diagnostics and fix prefix regressions directly.

## License

[MIT](LICENSE)
