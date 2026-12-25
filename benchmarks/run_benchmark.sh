#!/usr/bin/env bash
# Reproducible synthetic benchmark for cacheburn:
#   1. Generates 500 synthetic multi-agent sessions (50,000 turns total, zero real user data)
#   2. Measures end-to-end CLI scan p50/p95 latency, sessions/sec, turns/sec, and peak RSS memory
#   3. Measures proxy DiffPrefix latency (microseconds/diff) at 16 KiB and 64 KiB payload sizes
#   4. Writes raw JSON results to benchmarks/results/benchmark-v0.1.0.json
set -euo pipefail

ROOT_DIR="$(cd "$(dirname "$0")/.." && pwd)"
OUT_JSON="${ROOT_DIR}/benchmarks/results/benchmark-v0.1.0.json"
TMP_DATA="$(mktemp -d "${TMPDIR:-/tmp}/cacheburn-bench.XXXXXX")"
BIN_PATH="${TMP_DATA}/cacheburn"
trap 'rm -rf "${TMP_DATA}"' EXIT

mkdir -p "$(dirname "${OUT_JSON}")"

echo "Building static cacheburn binary..."
(cd "${ROOT_DIR}" && CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o "${BIN_PATH}" ./cmd/cacheburn)

echo "Generating synthetic 500-session (50,000-turn) dataset in ${TMP_DATA}/logs ..."
python3 - "${TMP_DATA}/logs" "${BIN_PATH}" "${ROOT_DIR}" "${OUT_JSON}" <<'PY'
import json, math, os, platform, random, re, statistics, subprocess, sys, time
from datetime import datetime, timedelta, timezone

logs_dir, bin_path, root_dir, out_json = sys.argv[1:5]
os.makedirs(os.path.join(logs_dir, "claude"), exist_ok=True)
os.makedirs(os.path.join(logs_dir, "codex"), exist_ok=True)
os.makedirs(os.path.join(logs_dir, "opencode"), exist_ok=True)

rng = random.Random(20261225)
base_ts = datetime(2026, 11, 26, 8, 0, 0, tzinfo=timezone.utc)
total_sessions = 500
turns_per_session = 100
projects = ["demo-repo", "billing-api", "search-worker", "checkout-svc", "metrics-pipe"]

total_bytes = 0
for s in range(total_sessions):
    proj = projects[s % len(projects)]
    t = base_ts + timedelta(hours=s)
    ctx = 42000 + (s % 12) * 3000

    if s < 250:
        # 250 Claude Code sessions x 100 turns = 25,000 turns
        model = "claude-opus-4-6" if s % 3 == 0 else "claude-sonnet-4-6"
        sess_id = f"bench-claude-{s:03d}"
        lines = []
        for k in range(turns_per_session):
            if k == 0:
                inp, cw, cr = 350, ctx, 0
            elif k % 23 == 0:
                t += timedelta(seconds=480)
                inp, cw, cr = 310, ctx, 0
            elif k % 19 == 0:
                t += timedelta(seconds=55)
                cr = int(ctx * 0.15)
                cw = ctx - cr
                inp = 280
            elif k == 60:
                t += timedelta(seconds=45)
                ctx = int(ctx * 0.38)
                inp, cw, cr = 240, ctx, 0
            else:
                t += timedelta(seconds=30)
                inp, cw, cr = 220, 1200, ctx
            lines.append(json.dumps({
                "type": "assistant",
                "sessionId": sess_id,
                "cwd": f"/workspace/{proj}",
                "timestamp": t.isoformat().replace("+00:00", "Z"),
                "message": {
                    "id": f"m_{s}_{k}",
                    "role": "assistant",
                    "model": model,
                    "usage": {
                        "input_tokens": inp,
                        "cache_creation_input_tokens": cw,
                        "cache_read_input_tokens": cr,
                        "output_tokens": 310,
                    },
                },
            }))
            ctx += 900
        fp = os.path.join(logs_dir, "claude", f"{sess_id}.jsonl")
        payload = "\n".join(lines) + "\n"
        with open(fp, "w") as f:
            f.write(payload)
        total_bytes += len(payload)

    elif s < 400:
        # 150 Codex CLI sessions x 100 turns = 15,000 turns
        model = "gpt-5.2-codex" if s % 4 != 0 else "o3"
        sess_id = f"bench-codex-{s:03d}"
        lines = [json.dumps({
            "type": "session_meta",
            "timestamp": t.isoformat().replace("+00:00", "Z"),
            "payload": {"id": sess_id, "cwd": f"/workspace/{proj}", "model": model},
        })]
        tot_in, tot_c, tot_out = 0, 0, 0
        for k in range(turns_per_session):
            if k == 0:
                inp, cached = ctx, 0
            elif k % 25 == 0:
                t += timedelta(seconds=500)
                inp, cached = ctx + 600, 1000
            elif k % 17 == 0:
                t += timedelta(seconds=42)
                inp, cached = ctx + 700, int(ctx * 0.14)
            else:
                t += timedelta(seconds=28)
                inp, cached = ctx + 1200, int(ctx * 0.94)
            tot_in += inp
            tot_c += cached
            tot_out += 340
            lines.append(json.dumps({
                "type": "event_msg",
                "timestamp": t.isoformat().replace("+00:00", "Z"),
                "payload": {
                    "type": "token_count",
                    "info": {
                        "model": model,
                        "last_token_usage": {
                            "input_tokens": inp,
                            "cached_input_tokens": cached,
                            "output_tokens": 340,
                            "total_tokens": inp + 340,
                        },
                        "total_token_usage": {
                            "input_tokens": tot_in,
                            "cached_input_tokens": tot_c,
                            "output_tokens": tot_out,
                            "total_tokens": tot_in + tot_out,
                        },
                    },
                },
            }))
            ctx += 850
        fp = os.path.join(logs_dir, "codex", f"rollout-{sess_id}.jsonl")
        payload = "\n".join(lines) + "\n"
        with open(fp, "w") as f:
            f.write(payload)
        total_bytes += len(payload)

    else:
        # 100 OpenCode sessions x 100 turns = 10,000 turns
        sess_id = f"bench-opencode-{s:03d}"
        lines = []
        for k in range(turns_per_session):
            if k == 0:
                inp, cw, cr = 300, ctx, 0
            elif k % 24 == 0:
                t += timedelta(seconds=470)
                inp, cw, cr = 270, ctx, 0
            elif k % 18 == 0:
                t += timedelta(seconds=50)
                cr = int(ctx * 0.16)
                cw = ctx - cr
                inp = 260
            else:
                t += timedelta(seconds=31)
                inp, cw, cr = 210, 1100, ctx
            lines.append(json.dumps({
                "type": "step_finish",
                "timestamp": int(t.timestamp() * 1000),
                "sessionID": sess_id,
                "modelID": "anthropic/claude-sonnet-4-5",
                "project": proj,
                "part": {
                    "type": "step-finish",
                    "tokens": {
                        "input": inp,
                        "output": 290,
                        "reasoning": 0,
                        "cache": {"read": cr, "write": cw},
                    },
                },
            }))
            ctx += 800
        fp = os.path.join(logs_dir, "opencode", f"{sess_id}.jsonl")
        payload = "\n".join(lines) + "\n"
        with open(fp, "w") as f:
            f.write(payload)
        total_bytes += len(payload)

print(f"Dataset ready: {total_sessions} files, {total_sessions * turns_per_session} turns, {total_bytes / (1024*1024):.2f} MiB")

# Warmup run
subprocess.run([bin_path, "scan", "--dir", logs_dir, "--since", "all", "--format", "json"], check=True, stdout=subprocess.DEVNULL)

# 15 measured end-to-end CLI runs
iterations = 15
latencies_ms = []
internal_parse_ms = []
rss_mb_samples = []
last_report = None

is_darwin = platform.system() == "Darwin"
time_cmd = ["/usr/bin/time", "-l"] if is_darwin else ["/usr/bin/time", "-v"]

for i in range(iterations):
    t0 = time.perf_counter()
    proc = subprocess.run(
        time_cmd + [bin_path, "scan", "--dir", logs_dir, "--since", "all", "--format", "json"],
        capture_output=True, text=True, check=True
    )
    elapsed_ms = (time.perf_counter() - t0) * 1000.0
    latencies_ms.append(elapsed_ms)
    rep = json.loads(proc.stdout)
    last_report = rep
    internal_parse_ms.append(rep["scan_duration_ms"])

    stderr = proc.stderr
    if is_darwin:
        m = re.search(r"(\d+)\s+maximum resident set size", stderr)
        if m:
            rss_mb_samples.append(int(m.group(1)) / (1024 * 1024))
    else:
        m = re.search(r"Maximum resident set size \(kbytes\):\s*(\d+)", stderr)
        if m:
            rss_mb_samples.append(int(m.group(1)) / 1024.0)

# Measure `cacheburn demo` cold/warm CLI latency (10 runs)
demo_latencies_ms = []
for _ in range(10):
    t0 = time.perf_counter()
    subprocess.run([bin_path, "demo", "--format", "json"], check=True, stdout=subprocess.DEVNULL)
    demo_latencies_ms.append((time.perf_counter() - t0) * 1000.0)

# Measure proxy DiffPrefix Go benchmarks
bench_proc = subprocess.run(
    ["go", "test", "-run=^$", "-bench=BenchmarkDiffPrefix", "-benchmem", "-benchtime=500ms", "./internal/proxy"],
    cwd=root_dir, capture_output=True, text=True, check=True
)
proxy_benches = {}
for line in bench_proc.stdout.splitlines():
    m = re.match(r"^(BenchmarkDiffPrefix\S+)\s+(\d+)\s+([\d.]+)\s+ns/op\s+(\d+)\s+B/op\s+(\d+)\s+allocs/op", line)
    if m:
        name = m.group(1).split("-")[0]
        ns_op = float(m.group(3))
        proxy_benches[name] = {
            "iterations": int(m.group(2)),
            "ns_per_op": round(ns_op, 1),
            "us_per_diff": round(ns_op / 1000.0, 2),
            "bytes_per_op": int(m.group(4)),
            "allocs_per_op": int(m.group(5)),
        }

def percentile(vals, p):
    s = sorted(vals)
    idx = (len(s) - 1) * p
    lo = math.floor(idx)
    hi = math.ceil(idx)
    if lo == hi:
        return s[lo]
    return s[lo] + (s[hi] - s[lo]) * (idx - lo)

p50_ms = percentile(latencies_ms, 0.50)
p95_ms = percentile(latencies_ms, 0.95)
mean_ms = statistics.mean(latencies_ms)
sessions_per_sec = total_sessions / (p50_ms / 1000.0)
turns_per_sec = (total_sessions * turns_per_session) / (p50_ms / 1000.0)

# Collect host info safely (no usernames or hostnames)
go_ver = subprocess.check_output(["go", "version"], text=True).strip()
cpu_brand = platform.processor() or platform.machine()
if is_darwin:
    try:
        cpu_brand = subprocess.check_output(["sysctl", "-n", "machdep.cpu.brand_string"], text=True).strip()
    except Exception:
        pass

result = {
    "version": "v0.1.0",
    "generated_at_utc": datetime.now(timezone.utc).strftime("%Y-%m-%dT%H:%M:%SZ"),
    "environment": {
        "os": platform.system().lower(),
        "arch": platform.machine(),
        "cpu": cpu_brand,
        "cpu_count": os.cpu_count(),
        "go_version": go_ver,
    },
    "dataset": {
        "synthetic": True,
        "sessions": last_report["sessions_analyzed"],
        "turns": last_report["turns_analyzed"],
        "files": last_report["files_scanned"],
        "total_size_mib": round(total_bytes / (1024 * 1024), 2),
        "agents": {
            "claude_sessions": 250,
            "codex_sessions": 150,
            "opencode_sessions": 100,
        },
    },
    "scan_cli": {
        "iterations": iterations,
        "p50_ms": round(p50_ms, 2),
        "p95_ms": round(p95_ms, 2),
        "mean_ms": round(mean_ms, 2),
        "min_ms": round(min(latencies_ms), 2),
        "max_ms": round(max(latencies_ms), 2),
        "internal_parse_p50_ms": round(percentile(internal_parse_ms, 0.50), 2),
        "sessions_per_sec_p50": round(sessions_per_sec, 1),
        "turns_per_sec_p50": round(turns_per_sec, 1),
        "peak_rss_mib_median": round(statistics.median(rss_mb_samples), 2) if rss_mb_samples else None,
        "peak_rss_mib_max": round(max(rss_mb_samples), 2) if rss_mb_samples else None,
        "cache_hit_rate_pct": round(last_report["cache_hit_rate_pct"], 2),
        "avoidable_waste_usd": round(last_report["avoidable_waste_usd"], 2),
        "miss_events_detected": last_report["total_miss_events"],
    },
    "demo_cli": {
        "iterations": len(demo_latencies_ms),
        "p50_ms": round(percentile(demo_latencies_ms, 0.50), 2),
        "p95_ms": round(percentile(demo_latencies_ms, 0.95), 2),
    },
    "proxy_prefix_diff": proxy_benches,
}

with open(out_json, "w") as f:
    json.dump(result, f, indent=2)
    f.write("\n")

print(json.dumps(result, indent=2))
PY
