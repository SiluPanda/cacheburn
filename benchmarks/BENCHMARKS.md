# cacheburn Benchmarks (v0.1.0)

All measurements below are produced by [`benchmarks/run_benchmark.sh`](./run_benchmark.sh) against a 100% synthetic multi-agent dataset generated on the fly in a temporary directory. Zero real user transcripts are read or included.

Raw JSON output: [`benchmarks/results/benchmark-v0.1.0.json`](./results/benchmark-v0.1.0.json).

## Hardware and Toolchain

| Parameter | Value |
|---|---|
| OS / Arch | `darwin` / `arm64` |
| CPU | Apple M4 (10 cores) |
| Go Toolchain | `go1.26.0 darwin/arm64` (`CGO_ENABLED=0`, `go.mod` floor `1.22`) |
| Static Binary Size | 6.7 MiB (`-trimpath -ldflags="-s -w"`) |

## Synthetic Dataset

Generated deterministically with seed `20261225`:

- **500 JSONL files / 500 sessions / 50,000 turns** (`16.06 MiB` uncompressed JSONL on disk)
- **Multi-agent mix:** 250 Claude Code sessions (25,000 turns), 150 Codex CLI sessions (15,000 turns), 100 OpenCode sessions (10,000 turns)
- **Mix of healthy warm hits and synthetic miss events:** 4,350 avoidable miss events across all root causes

## Measured Results

### 1. End-to-End CLI Log Scan (`cacheburn scan --dir <tmp> --since all --format json`)

Measured across 15 warm-cache iterations (1 warmup run discarded) including process startup, directory walk, parallel JSONL parsing, streaming deduplication, pricing, root-cause attribution, and JSON serialization:

| Metric | Measured Value |
|---|---:|
| CLI wall-clock latency (p50) | **97.44 ms** |
| CLI wall-clock latency (p95) | **101.54 ms** |
| CLI wall-clock latency (min / mean / max) | 87.29 ms / 95.79 ms / 101.71 ms |
| Internal scan + parse duration (p50) | **77.89 ms** |
| Session throughput (at p50) | **5,131.1 sessions/sec** |
| Turn throughput (at p50) | **513,113.9 turns/sec** |
| Peak RSS memory (median / max) | **51.52 MiB** / 53.08 MiB |

### 2. Zero-Setup Demo (`cacheburn demo --format json`)

Includes scanning 15 embedded synthetic sessions (424 turns across Claude Code, Codex CLI, and OpenCode) plus spinning up the real in-process HTTP reverse proxy on `127.0.0.1` loopback and replaying 3 `/v1/messages` payloads:

| Metric | Measured Value (10 runs) |
|---|---:|
| CLI wall-clock latency (p50) | **12.69 ms** |
| CLI wall-clock latency (p95) | **13.73 ms** |

### 3. Proxy Byte-Exact Prefix-Diff Engine (`go test -bench=BenchmarkDiffPrefix -benchmem ./internal/proxy`)

Measures `proxy.DiffPrefix(prev, curr)` locating the exact wire byte offset, JSON path (`tools[...].name`), and reorder classification in memory:

| Payload Size | Latency (us/diff) | Throughput | Allocations |
|---|---:|---:|---:|
| 16 KiB JSON request | **53.65 us/diff** | ~18,639 diffs/sec | 10,357 B/op, 191 allocs/op |
| 64 KiB JSON request | **249.03 us/diff** | ~4,016 diffs/sec | 10,356 B/op, 191 allocs/op |

## Reproduce Locally

```bash
./benchmarks/run_benchmark.sh
```
