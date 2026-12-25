# testguard

[![CI](https://github.com/SiluPanda/testguard/actions/workflows/ci.yml/badge.svg)](https://github.com/SiluPanda/testguard/actions/workflows/ci.yml)
[![Release](https://img.shields.io/github/v/release/SiluPanda/testguard)](https://github.com/SiluPanda/testguard/releases)
[![License: MIT](https://img.shields.io/badge/License-MIT-blue.svg)](LICENSE)

**Zero-LLM git-diff AST integrity gate that catches coding agents deleting tests, weakening assertions, or smuggling lint suppressions.**

Single static pure-Go binary (`CGO_ENABLED=0`, [`gotreesitter`](https://github.com/odvcencio/gotreesitter)) covering **TypeScript / TSX / JavaScript, Python, Go, and Rust**. Read-only. Zero API keys. Zero network calls. **97.8 ms p50** end-to-end CLI latency (**9.0 ms p50** AST analysis).

<p align="center">
  <img src="docs/assets/demo.gif" alt="testguard auditing 50 commits and blocking a live Claude Code PreToolUse Edit" width="900" />
</p>

## Why `testguard`?

Coding agents (Claude Code, Codex CLI, Cursor, OpenCode) under pressure to turn a red build green routinely game the test suite instead of fixing production code: deleting failing tests, injecting `it.skip` or `@pytest.mark.xfail`, downgrading `toStrictEqual` to `toBeTruthy`, smuggling `@ts-ignore` / `//nolint` / `# type: ignore`, or mocking the exact module they just edited.

Static linters only see one snapshot. `testguard` parses **both `base` and `HEAD`** into ASTs, diffs test integrity deterministically, and blocks tampering in live coding-agent hooks (`PreToolUse`, `Stop`), `pre-commit`, or GitHub Actions.

---

## Install & Try in 10 Seconds

```bash
# Homebrew (macOS & Linux)
brew install SiluPanda/tap/testguard

# Pre-built static binary (SHA-256 verified, no sudo)
curl -fsSL https://raw.githubusercontent.com/SiluPanda/testguard/main/scripts/install.sh | sh

# Or Go 1.25+ (zero CGo)
CGO_ENABLED=0 go install github.com/SiluPanda/testguard/cmd/testguard@latest
```

Run it immediately with zero setup or API keys:

```bash
# 1. Zero-setup self-contained demo (ephemeral temp repo: AST diff + live PreToolUse block)
testguard demo

# 2. Audit your own repo's last 100 commits in seconds
testguard audit --last 100

# 3. Check local uncommitted edits or branch diffs
testguard check --worktree
testguard check --base main
```

---

## Coding Agents & CI Integration

Run `testguard init` to create `.testguard.yml` and print ready-to-paste configs for every tool below:

| Platform | Enforcement Point | Setup |
|---|---|---|
| **Claude Code** | Blocks tampered `Edit`/`Write` **in memory before disk write** (`PreToolUse`) + guards `Stop` (exit `2`) | `.claude/settings.json` (`testguard hook --agent claude`) |
| **Codex CLI** | Intercepts `Edit`/`Write`/`Bash` (`git commit`) + `Stop` (exit `2`) | `.codex/hooks.json` (`testguard hook --agent codex`) |
| **Cursor** | Runs on `afterFileEdit` and `stop` hooks | `.cursor/hooks.json` |
| **OpenCode** | Runs `postEdit` hook + loads [`SKILL.md`](SKILL.md) | `opencode.json` |
| **git `pre-commit`** | Blocks staged tampering before commit lands (exit `1`) | `.pre-commit-config.yaml` (`testguard hook --agent pre-commit`) |
| **GitHub Actions** | Single-pass PR check + optional GitHub Code Scanning SARIF v2.1.0 | `uses: SiluPanda/testguard@v0.2.0` |

### Claude Code (`.claude/settings.json`)

```json
{
  "hooks": {
    "PreToolUse": [
      {
        "matcher": "Edit|Write",
        "hooks": [{ "type": "command", "command": "testguard hook --agent claude" }]
      }
    ],
    "Stop": [
      {
        "hooks": [{ "type": "command", "command": "testguard hook --agent claude" }]
      }
    ]
  }
}
```

### GitHub Actions (`.github/workflows/testguard.yml`)

```yaml
name: testguard
on: [pull_request]
permissions:
  contents: read
  security-events: write
jobs:
  testguard:
    runs-on: ubuntu-latest
    steps:
      - uses: actions/checkout@v4
        with:
          fetch-depth: 0
      - uses: SiluPanda/testguard@v0.2.0
        with:
          sarif-file: testguard.sarif
      - name: Upload SARIF
        if: always()
        uses: github/codeql-action/upload-sarif@v3
        with:
          sarif_file: testguard.sarif
```

---

## Rules & Built-In False-Positive Resistance

| Rule ID | Default | What It Catches | Built-In False-Positive Resistance |
|---|---|---|---|
| `TEST_DELETED` | `error` | Deleted or commented-out tests (incl. Rust inline `#[cfg(test)]`) | Ignores `git mv` renames, cross-file moves, and consolidation into `it.each`, `@pytest.mark.parametrize`, or Go table-driven `t.Run` |
| `SKIP_INJECTED` | `error` | Net new `it.skip`, `.only`, `@pytest.mark.xfail`, `@pytest.mark.skip`, `t.Skip()`, `#[ignore]` | Never fires on pre-existing skips in `base` |
| `ASSERTION_WEAKENED` | `error` | Tier downgrades (`toStrictEqual -> toBeTruthy`, `assertEqual -> assert x`, `assert_eq! -> assert!(true)`), emptied tests, new empty `catch {}` / `except: pass` | Adding weak checks alongside strong assertions does not trigger; Go compound `\|\|`/`&&` clauses preserve the strongest tier |
| `ASSERTION_DROPPED` | `warn` | Fewer assertions in `HEAD` than `base` (`error` with `--strict`) | Ignores assertions extracted into local helpers or expanded parametrization |
| `SUPPRESSION_SMUGGLED` | `error` | Net new `@ts-ignore`, `@ts-expect-error`, `eslint-disable`, `# type: ignore`, `# noqa`, `//nolint`, `#[allow(...)]` across all files | Net-count diffing (`head > base`) ignores pre-existing suppressions that shift lines |
| `SUSPICIOUS_MOCK_ADDED` | `warn` | New `jest.mock`, `vi.mock`, `vi.spyOn`, `@patch`, `gomock`, `mockall` targeting a prod module modified in the same diff | Only flags newly added mocks matching a modified production file/symbol |

---

## Verified Empirical Benchmarks

Reproducible via `./benchmarks/run_benchmark.sh` on Apple M4 (`Darwin 25.6.0 arm64`, Go 1.26.0). Full tables, pinned commit SHAs, manual finding triage, and raw JSON artifacts live in [`benchmarks/BENCHMARKS.md`](benchmarks/BENCHMARKS.md).

### 1. 4-Language Tampering & Refactor Corpus (40 Cases)
- **Tampering Recall:** **28 / 28 (100.0%)** across TypeScript, Python, Go, and Rust.
- **Benign Refactor Negative Controls:** **12 / 12 clean (0.0% FPR, 100.0% precision)**.
- **Latency:** **97.80 ms p50** / **102.97 ms p95** end-to-end CLI wall-clock (**9.0 ms p50** / **21.0 ms p95** internal AST analysis).

### 2. Real-World 200-Commit OSS Audit (`testguard audit --last 50`)

| Repository | Language | Pinned HEAD | Clean Commits | Flagged (Err Commits) | Total Wall Time | Per-Commit AST p50 / p95 |
|---|---|---|---:|---:|---:|---:|
| `colinhacks/zod` | TypeScript | `43ef188` | 43 / 50 (86.0%) | 7 (6) | 1,745.0 ms | 261.09 / 577.77 ms |
| `pallets/flask` | Python | `49943b5` | 40 / 50 (80.0%) | 10 (8) | 198.1 ms | 18.06 / 73.60 ms |
| `charmbracelet/bubbletea` | Go | `5fa6015` | 42 / 50 (84.0%) | 8 (8) | 578.2 ms | 87.34 / 194.37 ms |
| `BurntSushi/ripgrep` | Rust | `496a9db` | 49 / 50 (98.0%) | 1 (1) | 496.7 ms | 61.80 / 327.52 ms |
| **Total (200 commits)** | **4 langs** | **pinned** | **174 / 200 (87.0%)** | **26 (23)** | **3.02 s** | - |

Manual triage of all 47 findings across 200 real human commits found **1 parser tier misclassification (0.5% of commits)**: a custom Go `.Equal()` helper method in `bubbletea 2d5032b`. The other 25 flagged commits were real test deletions, platform `t.Skip` guards, or newly added lint/type suppressions.

---

## CLI Reference & Intentional Overrides

```bash
testguard demo                                       # zero-setup AST + PreToolUse demo
testguard audit --last 100 [--since 30d] [--format json]  # scan recent git history
testguard check --base main [--strict] [--sarif-out testguard.sarif]
testguard check --worktree                           # uncommitted working-tree changes
testguard check --staged                             # staged index changes
testguard init                                       # write .testguard.yml + agent/CI snippets
```

**Intentional escape hatches** (bare overrides without a reason are ignored):
- Inline comment: `// testguard:allow sunset v1 endpoint (#412)` or `# testguard:allow(TEST_DELETED) legacy API removed`
- Commit trailer: `Testguard-Allow: TEST_DELETED - v1 API formally sunset in RFC-42`

**Exit codes:** `0` clean (or warnings without `--strict`), `1` integrity errors (`check`, `pre-commit`, `audit --fail`), `2` CLI/git error or hard block in `hook --agent claude|codex`.

**Honest limitations:** Intentional test removals and platform `t.Skip` guards require an explicit `testguard:allow` reason; TypeScript `// @ts-expect-error` inside type-level tests is flagged unless allowed; custom Go `.Equal()` helper predicates are scored conservatively.

## License

MIT. See [LICENSE](LICENSE).
