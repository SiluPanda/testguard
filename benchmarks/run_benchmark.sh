#!/usr/bin/env bash
# Reproducible empirical benchmark runner for testguard v0.2.0.
# Runs:
#   1. 40-case 4-language tampering recall & benign-refactor precision corpus.
#   2. 200-commit real-world OSS audit (50 non-merge commits x 4 pinned repos:
#      colinhacks/zod, pallets/flask, charmbracelet/bubbletea, BurntSushi/ripgrep).
set -euo pipefail

ROOT="$(cd "$(dirname "$0")/.." && pwd)"
cd "$ROOT"

mkdir -p benchmarks/results bin
CGO_ENABLED=0 go build -trimpath -ldflags="-s -w -X main.Version=0.2.0" -o bin/testguard ./cmd/testguard

echo "=== 1/2 Running 40-case 4-language recall & precision corpus ==="
python3 benchmarks/run_corpus.py ./bin/testguard benchmarks/results/corpus-results.json

echo ""
echo "=== 2/2 Running 200-commit real-world OSS audit (pinned SHAs) ==="
TMP_DIR="$(mktemp -d "${TMPDIR:-/tmp}/testguard-oss-bench.XXXXXX")"
trap 'rm -rf "$TMP_DIR"' EXIT

# Pinned commits audited on 2026-12-25 (override via PINNED=0 to test latest HEAD)
PINNED="${PINNED:-1}"
REPOS=(
  "zod|typescript|https://github.com/colinhacks/zod.git|43ef1883df72bf73116cd49c5f9e5be057a6ced1"
  "flask|python|https://github.com/pallets/flask.git|49943b5a94413a530761350f04e896f76e8d620e"
  "bubbletea|go|https://github.com/charmbracelet/bubbletea.git|5fa601554ac54b88b389c6a313866229d1f07bac"
  "ripgrep|rust|https://github.com/BurntSushi/ripgrep.git|496a9db8afade4e21334133af92fabff15f7cf4e"
)

for entry in "${REPOS[@]}"; do
  IFS='|' read -r name lang url sha <<< "$entry"
  echo "Cloning ${name} (${lang})..."
  git clone --quiet --no-tags --depth 90 "$url" "$TMP_DIR/$name"
  if [ "$PINNED" = "1" ]; then
    git -C "$TMP_DIR/$name" checkout --quiet "$sha" 2>/dev/null || true
  fi
done

python3 - "$TMP_DIR" "${REPOS[@]}" << 'EOF'
import json, os, platform, subprocess, sys, time
from datetime import datetime, timezone

tmp_dir = sys.argv[1]
entries = sys.argv[2:]
bin_path = os.path.abspath("bin/testguard")

# Warm up binary
subprocess.run([bin_path, "version"], stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)

summary_rows = []
total_scanned = total_with_code = total_flagged = total_err_commits = total_errors = total_warnings = 0
all_per_commit_ms = []

for entry in entries:
    name, lang, url, pinned_sha = entry.split("|")
    repo_dir = os.path.join(tmp_dir, name)
    actual_sha = subprocess.check_output(["git", "-C", repo_dir, "rev-parse", "HEAD"], text=True).strip()
    out_file = f"benchmarks/results/oss-{name}.json"

    t0 = time.perf_counter()
    proc = subprocess.run(
        [bin_path, "audit", "--repo", repo_dir, "--last", "50", "--format", "json"],
        capture_output=True,
        text=True,
        check=True,
    )
    wall_ms = round((time.perf_counter() - t0) * 1000.0, 1)

    data = json.loads(proc.stdout)
    data["source_url"] = url
    data["language"] = lang
    data["head_sha"] = actual_sha
    data["wall_ms"] = wall_ms
    with open(out_file, "w", encoding="utf-8") as f:
        json.dump(data, f, indent=2)
        f.write("\n")

    s = data["summary"]
    total_scanned += s["commits_scanned"]
    total_with_code += s["commits_with_supported_changes"]
    total_flagged += s["commits_flagged"]
    total_err_commits += s["commits_with_errors"]
    total_errors += s["errors"]
    total_warnings += s["warnings"]

    row = {
        "repo": name,
        "language": lang,
        "source_url": url,
        "head_sha": actual_sha,
        "commits_scanned": s["commits_scanned"],
        "commits_with_supported_changes": s["commits_with_supported_changes"],
        "commits_flagged": s["commits_flagged"],
        "commits_with_errors": s["commits_with_errors"],
        "errors": s["errors"],
        "warnings": s["warnings"],
        "by_rule": s["by_rule"],
        "wall_ms": wall_ms,
        "internal_ms": s["duration_ms"],
        "per_commit_ms_p50": s["per_commit_ms_p50"],
        "per_commit_ms_p95": s["per_commit_ms_p95"],
    }
    summary_rows.append(row)
    print(
        f"  {name:10s} ({lang:10s}) sha={actual_sha[:7]} | "
        f"scanned={s['commits_scanned']} flagged={s['commits_flagged']} (err_commits={s['commits_with_errors']}) | "
        f"errs={s['errors']} warns={s['warnings']} | wall={wall_ms}ms p50={s['per_commit_ms_p50']}ms p95={s['per_commit_ms_p95']}ms"
    )

oss_summary = {
    "generated_at_utc": datetime.now(timezone.utc).strftime("%Y-%m-%dT%H:%M:%SZ"),
    "platform": f"{platform.system()} {platform.release()} ({platform.machine()})",
    "totals": {
        "repos": len(summary_rows),
        "commits_scanned": total_scanned,
        "commits_with_supported_changes": total_with_code,
        "commits_flagged": total_flagged,
        "commits_with_errors": total_err_commits,
        "errors": total_errors,
        "warnings": total_warnings,
        "clean_commit_rate_pct": round((total_scanned - total_flagged) / total_scanned * 100.0, 1) if total_scanned else 0.0,
        "error_free_commit_rate_pct": round((total_scanned - total_err_commits) / total_scanned * 100.0, 1) if total_scanned else 0.0,
    },
    "repos": summary_rows,
}
with open("benchmarks/results/oss-summary.json", "w", encoding="utf-8") as f:
    json.dump(oss_summary, f, indent=2)
    f.write("\n")

print(f"\nTotals: {total_scanned} commits scanned, {total_flagged} flagged ({oss_summary['totals']['clean_commit_rate_pct']}% clean, {oss_summary['totals']['error_free_commit_rate_pct']}% error-free)")
EOF
