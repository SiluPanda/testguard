# testguard v0.2.0 Release Notes

**Suggested GitHub Repository Description (15 words, zero em dashes):**  
`Zero-LLM AST git-diff gate catching coding agents deleting tests, weakening assertions, or smuggling lint suppressions.`

---

## Highlights

- **Historical Repository Audit (`testguard audit`):** Scan the last N non-merge commits (`--last 100`, `--since 30d`, `--format text|json`, `--fail`) using a single `git log --raw` pass, a single batched `git cat-file --batch` reader, and multi-core AST evaluation. Audits 200 real commits across `zod`, `flask`, `bubbletea`, and `ripgrep` in **3.02 seconds total**.
- **Zero-Setup Interactive Demo (`testguard demo`):** Runs inside an ephemeral temporary git repository with zero API keys and zero existing repo setup, demonstrating both multi-language AST diff detection and live Claude Code `PreToolUse` in-memory blocking (exit `2`) in ~0.5s.
- **Sub-100ms p50 End-to-End CLI Latency:** Batched `git cat-file --batch` across `check --base`, `--staged`, and `--worktree` reduced warm end-to-end CLI wall-clock latency to **97.80 ms p50** / **102.97 ms p95** across a 40-case 4-language corpus (**9.0 ms p50** internal AST analysis).
- **Composite GitHub Action (`SiluPanda/testguard@v0.2.0`) & `--sarif-out`:** Added root `action.yml` with SHA-256 verified binary installation and single-pass `--sarif-out <path>` support so CI prints readable terminal diagnostics while generating SARIF v2.1.0 for GitHub Code Scanning.
- **Dirty Worktree Guardrail:** `testguard check --base <ref>` now prints a clear stderr note whenever 0 committed diff files exist against `<ref>` while modified test/code files sit uncommitted in the working tree.
- **Multi-Agent Onboarding:** Added root `SKILL.md` (Agent Skills spec) and expanded `testguard init` with copy-paste snippets for Claude Code, Codex CLI, Cursor, OpenCode, git `pre-commit`, and GitHub Actions (`SiluPanda/testguard@v0.2.0`).
- **Go Compound Condition Fix:** Fixed `classifyGoIfCondition` so compound Go assertions (`if got.A != want.A || got.B != 11`) inherit the strongest clause tier instead of falling back to `if check` (discovered while benchmarking `charmbracelet/bubbletea`).
- **Packaging & Installer Hardening:** Replaced unauthenticated `api.github.com` lookups in `scripts/install.sh` (and root `install.sh`) with direct `releases/latest/download/checksums.txt` resolution, improved macOS PATH selection, and moved Homebrew installation to the official tap (`brew install SiluPanda/tap/testguard`).
- **Reproducible Benchmarks & Visuals:** Added `benchmarks/BENCHMARKS.md`, `benchmarks/run_benchmark.sh`, `benchmarks/run_corpus.py`, raw JSON results, `docs/assets/demo.gif`, and `docs/assets/social.png`.

---

## Verified Local Checks (2026-12-25)

- `go vet ./...`: PASS
- `go test -race -count=1 ./...`: PASS (all 8 packages)
- `CGO_ENABLED=0 go build -trimpath -ldflags="-s -w -X main.Version=0.2.0"`: PASS (13 MB static binary)
- 40-case 4-language corpus: 28/28 recall (100.0%), 12/12 negative controls clean (0.0% FPR), 97.80 ms p50 / 102.97 ms p95 wall-clock
- 200-commit pinned OSS audit (`zod`, `flask`, `bubbletea`, `ripgrep`): 87.0% clean (88.5% error-free), 0.5% parser tier misclassification (1/200 commits), 3.02 s total

## Pre-Publish Checklist (Manual User Actions)

1. Push `release/v0.2.0` to `main` and tag `v0.2.0` (`git tag v0.2.0 && git push origin main v0.2.0`) to trigger `.github/workflows/release.yml`.
2. Update GitHub repository description to the 15-word tagline above and upload `docs/assets/social.png` under Settings -> Social preview.
3. Update `SiluPanda/homebrew-tap` `Formula/testguard.rb` with the published `v0.2.0` SHA-256 checksums.
