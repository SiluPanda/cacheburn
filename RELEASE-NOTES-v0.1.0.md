# cacheburn v0.1.0 Release Notes

Initial release of `cacheburn`: a zero-dependency, static Go (`CGO_ENABLED=0`) prompt-cache miss profiler and local byte-exact prefix-diff proxy for AI coding agents.

## Highlights

- **Zero-Setup Offline Profiler (`cacheburn` / `cacheburn scan`)**
  - Auto-discovers local JSONL/JSON token telemetry for **Claude Code** (`~/.claude/projects/**/*.jsonl`), **Codex CLI** (`~/.codex/sessions/**/*.jsonl`), and **OpenCode** (`~/.local/share/opencode/storage`, `~/.opencode/sessions`), plus `--dir`, `--agent`, `--since`, `--ttl`, and `--format text|json|markdown`.
  - Deduplicates Claude Code streaming `message.id` chunks and Codex CLI duplicate `token_count` telemetry ticks; reads arbitrarily large JSONL lines without 64 KiB scanner truncation.
  - Prices cache reads, 5-minute and 1-hour cache writes, and uncached input using transparent public per-model API pricing tables (`cacheburn pricing`), configurable via `--pricing <file.json>`.
  - Ranks avoidable cache burn in dollars across four root causes (`TTL_IDLE_CLIFF`, `MID_SESSION_PREFIX_BUST`, `COMPACTION_RELOAD`, `UNCACHED_LARGE_TURN`) with concrete fix recommendations.
  - Includes `--share` redacted mode stripping all local file paths, project names, and session IDs.
- **Local Byte-Exact Prefix-Diff Proxy (`cacheburn trace`)**
  - Transparent reverse proxy with instant SSE passthrough (`FlushInterval: -1`) for Anthropic Messages API, OpenAI Chat Completions / Responses API, and local `vLLM` / `llama-server` endpoints.
  - Diffs consecutive request payloads strictly in memory and pinpoints the exact wire byte offset and JSON path (`system[0].text`, `tools[4].name`, `messages[2]`), distinguishing clean conversation appends (`PREFIX_INTACT`) from tool reorders, timestamp drift, and mid-history mutations (`PREFIX_BUSTED`).
  - Never writes `Authorization` headers, API keys, cookies, or request bodies to disk.
- **Instant Synthetic Demo (`cacheburn demo`)**
  - Runs against embedded 100% synthetic multi-agent fixtures plus a live in-process `127.0.0.1` loopback proxy catching a `tools[4].name` reorder at byte 4,812 in ~12.7ms p50.

## Verified Synthetic Benchmarks (Apple M4, Go 1.26, `CGO_ENABLED=0`)

- **500 sessions / 50,000 turns (16.06 MiB JSONL):** 97.44 ms p50 (101.54 ms p95), 5,131 sessions/sec, 513,114 turns/sec, 51.52 MiB median peak RSS.
- **`cacheburn demo` end-to-end CLI:** 12.69 ms p50 (13.73 ms p95).
- **`proxy.DiffPrefix` latency:** 53.65 us/diff (16 KiB payload), 249.03 us/diff (64 KiB payload).

See [`benchmarks/BENCHMARKS.md`](benchmarks/BENCHMARKS.md) and [`benchmarks/results/benchmark-v0.1.0.json`](benchmarks/results/benchmark-v0.1.0.json) for full details and reproduction steps.

## Install

```bash
brew install SiluPanda/tap/cacheburn
# or
curl -fsSL https://raw.githubusercontent.com/SiluPanda/cacheburn/main/scripts/install.sh | sh
```
