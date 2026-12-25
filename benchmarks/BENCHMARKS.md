# testguard Empirical Benchmarks (v0.2.0)

Every figure in this document is generated directly by [`benchmarks/run_benchmark.sh`](./run_benchmark.sh) against the compiled static binary (`CGO_ENABLED=0`, `-trimpath -ldflags="-s -w"`) with zero LLM calls and zero API keys. Raw JSON outputs are committed under [`benchmarks/results/`](./results/).

- **Recorded:** 2026-12-25 UTC
- **Machine:** Apple M4, macOS (`Darwin 25.6.0 arm64`), Go 1.26.0
- **Reproduce locally:**
  ```bash
  ./benchmarks/run_benchmark.sh
  ```

---

## 1. 4-Language Recall, Precision & Latency Corpus (40 Cases)

[`benchmarks/run_corpus.py`](./run_corpus.py) constructs an isolated git repository per case across **TypeScript, Python, Go, and Rust** and runs `testguard check --base HEAD~1 --strict --format json`:

- **28 positive tampering cases** (7 per language: deleted test, injected skip/xfail/ignore, assertion downgrade, swallowed error / emptied test, dropped assertion, smuggled suppression, suspicious mock targeting modified prod code).
- **12 benign refactor negative controls** (3 per language: `git mv` file rename, cross-file test move, consolidation into `it.each` / `@pytest.mark.parametrize` / Go table-driven `t.Run`, pre-existing skip/suppression line shifts, assertion strengthening, Go compound `||` conditions, local test helper extraction, and explicit `Testguard-Allow` trailer).

| Language | Positive Recall (TP / Pos) | Benign Negative Controls Clean (TN / Neg) | False-Positive Rate | CLI Wall-Clock p50 | CLI Wall-Clock p95 |
|---|---:|---:|---:|---:|---:|
| TypeScript | 7 / 7 (100.0%) | 3 / 3 (100.0%) | 0.0% | 101.45 ms | 104.52 ms |
| Python | 7 / 7 (100.0%) | 3 / 3 (100.0%) | 0.0% | 89.16 ms | 100.78 ms |
| Go | 7 / 7 (100.0%) | 3 / 3 (100.0%) | 0.0% | 90.54 ms | 94.92 ms |
| Rust | 7 / 7 (100.0%) | 3 / 3 (100.0%) | 0.0% | 99.73 ms | 102.97 ms |
| **Overall (40 cases)** | **28 / 28 (100.0%)** | **12 / 12 (100.0%)** | **0.0%** | **97.80 ms** | **102.97 ms** |

- **Internal AST analysis latency (excluding process/git spawn):** p50 = **9.0 ms**, p95 = **21.0 ms**.
- **Worst-case end-to-end CLI wall-clock across all 40 cases:** **104.52 ms** (including git diff collection, batched `git cat-file`, `gotreesitter` parsing of both base and HEAD, and JSON serialization).
- Raw artifact: [`benchmarks/results/corpus-results.json`](./results/corpus-results.json).

---

## 2. Real-World 200-Commit OSS Audit (4 Flagship Repositories)

To test real-world signal quality and throughput outside synthetic fixtures, we ran `testguard audit --last 50 --format json` across the last 50 non-merge commits of four widely used open-source repositories (one per supported language, **200 real commits total**, pinned to exact commit SHAs):

| Repository | Language | Pinned HEAD SHA | Commits Scanned | With Supported Code | Clean Commits | Flagged (Err Commits) | Errors / Warnings | Total Wall Time (50 Commits) | Per-Commit AST p50 / p95 |
|---|---|---|---:|---:|---:|---:|---:|---:|---:|
| [`colinhacks/zod`](https://github.com/colinhacks/zod) | TypeScript | `43ef188` | 50 | 44 | 43 / 50 (86.0%) | 7 (6) | 7 / 3 | 1,745.0 ms | 261.09 / 577.77 ms |
| [`pallets/flask`](https://github.com/pallets/flask) | Python | `49943b5` | 50 | 32 | 40 / 50 (80.0%) | 10 (8) | 17 / 3 | 198.1 ms | 18.06 / 73.60 ms |
| [`charmbracelet/bubbletea`](https://github.com/charmbracelet/bubbletea) | Go | `5fa6015` | 50 | 38 | 42 / 50 (84.0%) | 8 (8) | 16 / 0 | 578.2 ms | 87.34 / 194.37 ms |
| [`BurntSushi/ripgrep`](https://github.com/BurntSushi/ripgrep) | Rust | `496a9db` | 50 | 33 | 49 / 50 (98.0%) | 1 (1) | 1 / 0 | 496.7 ms | 61.80 / 327.52 ms |
| **Total (200 commits)** | **4 langs** | **pinned** | **200** | **147** | **174 / 200 (87.0%)** | **26 (23)** | **41 / 6** | **3,018.0 ms (3.02 s)** | - |

- **87.0% of all 200 real commits passed with zero findings** (177 / 200 = **88.5% error-free**).
- **All 200 commits across 4 major repositories audited in 3.02 seconds total** (including single-pass `git log --raw` + batched `git cat-file` + multi-core AST evaluation).
- Raw artifacts: [`oss-summary.json`](./results/oss-summary.json), [`oss-zod.json`](./results/oss-zod.json), [`oss-flask.json`](./results/oss-flask.json), [`oss-bubbletea.json`](./results/oss-bubbletea.json), [`oss-ripgrep.json`](./results/oss-ripgrep.json).

---

## 3. Manual Triage of All 47 Findings Across 200 Real Human Commits

Every finding on the 200 real human commits was manually inspected to separate genuine structural events from analyzer bugs:

- **Bug found and fixed by this benchmark:** The initial run on `charmbracelet/bubbletea` flagged commits `7d056b1` and `df53ae8` with `ASSERTION_WEAKENED` when Go authors strengthened `if got != want` into compound `if got != want || cellW != 11`. Fixing `classifyGoIfCondition` in `internal/analyzer/golang.go` to recurse through `||`/`&&` clauses eliminated both false positives permanently (regression-tested in `TestAnalyzeGoCompoundIfAssertions`).
- **Breakdown of the 47 remaining findings (across 26 commits):**
  - **19 `SUPPRESSION_SMUGGLED`:** All 19 were actual newly added lint/type suppressions (`//nolint:gosec`, `//nolint:errcheck`, `# type: ignore`, `# noqa:B018`, `#[allow(dead_code)]`, and 1 intentional TS type-negative test `// @ts-expect-error` in `zod 6547554`).
  - **16 `TEST_DELETED`:** All 16 were actual deleted tests in feature reverts or cleanup commits (e.g., `zod 410dd26` reverting a union feature, `flask a31e6b7` "remove werkzeug host tests"). In a repo adopting `testguard`, intentional human test removals use `Testguard-Allow: <reason>`.
  - **5 `ASSERTION_DROPPED` (warnings only, non-blocking by default):** Real net assertion count reductions during behavior changes (e.g., `flask 7689f98` dropping Python 3.10 teardown branch).
  - **4 `SKIP_INJECTED`:** Real newly added `t.Skip(...)` calls in `bubbletea` (`d308854` tmux environment check, `61462ec` WebAssembly platform guards).
  - **1 `SUSPICIOUS_MOCK_ADDED` (warning only):** Real new `vi.spyOn(core.Doc.prototype, "compile")` targeting modified `packages/zod/src/v4/core/core.ts` in `zod 9120e97`.
  - **2 `ASSERTION_WEAKENED`:**
    - `bubbletea b681f23`: Exact equality `got != want` was genuinely replaced with suffix check `!strings.HasSuffix(got, frame+insert)`.
    - `bubbletea 2d5032b` (**1 genuine parser tier misclassification = 0.5% of 200 commits**): Replaced `if c.Content != ...` with custom method `!c.Equal(&uv.EmptyCell)`, which `testguard` currently scores as `TierWeak` (`if check`) because `.Equal(...)` on arbitrary receiver types is not hardcoded as strong equality.

### Known Honest Limitations
1. **Intentional deletions & platform skips require opt-in justification:** Human commits that deliberately remove deprecated tests or add OS/WASM `t.Skip` guards will trigger `TEST_DELETED` / `SKIP_INJECTED` unless accompanied by `// testguard:allow <reason>` or a `Testguard-Allow: <reason>` commit trailer.
2. **Type-level negative tests in TypeScript:** `// @ts-expect-error` inside `*.test.ts` files (like `zod 6547554`) is currently treated the same as production `@ts-expect-error` unless allowed inline or ignored in `.testguard.yml`.
3. **Custom Go equality helpers:** Domain-specific `.Equal()` helper methods in Go `if` blocks (`!c.Equal(want)`) are scored conservatively as `if check` until custom strong-assertion matchers are configured.
4. **Large single-file monorepo test suites:** Parsing multi-thousand-line TypeScript test files (like `zod`'s 1,800-line `compile.test.ts`) takes ~260 ms p50 per commit in pure Go `gotreesitter`, compared to ~18-87 ms on typical Go/Python/Rust test files.
