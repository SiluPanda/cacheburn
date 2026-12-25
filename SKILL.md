---
name: cacheburn
description: Read-only prompt-cache miss profiler and local byte-exact prefix-diff proxy for Claude Code, Codex CLI, OpenCode, and vLLM/llama-server. Use to diagnose sudden token cost spikes, quantify avoidable cache misses in dollars, and locate the exact JSON path breaking prompt-cache prefixes.
---

# cacheburn Agent Skill

`cacheburn` is a single static Go binary (`CGO_ENABLED=0`, zero dependencies) that inspects local coding-agent token telemetry without reading prompt contents or making API calls, and offers a local in-memory reverse proxy to pinpoint mid-session prefix breaks to the exact byte offset and JSON path.

## Privacy Rules

- Always pass `--share` before pasting `cacheburn` output into issues, PRs, chat threads, or public reports so local file paths, project names, and session IDs are stripped.
- `cacheburn` never reads prompt text, never requires API keys, and never uploads transcripts.
- `cacheburn trace` diffs payloads strictly in memory and never writes `Authorization` headers, API keys, or request bodies to disk.

## Common Commands

1. **Instant synthetic demo (zero local logs touched):**
   ```bash
   cacheburn demo
   ```
2. **Audit the last 30 days of local coding-agent sessions:**
   ```bash
   cacheburn scan --since 30d --share
   ```
3. **Filter to one agent or emit JSON for scripts:**
   ```bash
   cacheburn scan --agent claude --since 7d --format json --share
   ```
4. **Catch the exact JSON path breaking prompt caching live:**
   ```bash
   cacheburn trace --listen 127.0.0.1:8787 --upstream https://api.anthropic.com
   # Then point the client at http://127.0.0.1:8787
   ```
5. **Inspect or override per-model public pricing rates:**
   ```bash
   cacheburn pricing
   cacheburn scan --pricing custom-pricing.json
   ```

## Root Causes and Fixes

- **`TTL_IDLE_CLIFF`**: Turn gap exceeded the 5-minute (300s) cache TTL, forcing a full cache rewrite. Batch follow-up prompts inside 5 minutes, use 1-hour extended cache TTL where supported, or start a fresh session after long breaks.
- **`MID_SESSION_PREFIX_BUST`**: `cache_read` dropped >30% within TTL. Run `cacheburn trace` to identify the mutating JSON path (typically dynamic system timestamps, MCP server tool-schema reordering, or mid-session `CLAUDE.md` reloads).
- **`COMPACTION_RELOAD`**: Abrupt context drop followed by fresh cache write. Start a new session on task boundaries instead of triggering repeated compactions.
- **`UNCACHED_LARGE_TURN`**: Prompt >4,000 tokens with zero cache read and zero cache creation. Verify prompt caching is enabled and static prefixes exceed the model's minimum token threshold (1,024-4,096 tokens).
