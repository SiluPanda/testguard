# testguard

[![CI](https://github.com/SiluPanda/testguard/actions/workflows/ci.yml/badge.svg)](https://github.com/SiluPanda/testguard/actions/workflows/ci.yml)
[![Release](https://img.shields.io/github/v/release/SiluPanda/testguard)](https://github.com/SiluPanda/testguard/releases)
[![License: MIT](https://img.shields.io/badge/License-MIT-blue.svg)](LICENSE)

**Zero-LLM, sub-200ms git-diff AST integrity gate and coding-agent hook that catches agents tampering with tests or reward-hacking builds.**

Supports **TypeScript / TSX / JavaScript**, **Python**, **Go**, and **Rust** in a single pure-Go static binary (`CGO_ENABLED=0`) powered by [`gotreesitter`](https://github.com/odvcencio/gotreesitter).

---

## Why `testguard`?

Coding agents (Claude Code, Codex CLI, Cursor, CI bots) under pressure to make a failing build turn green routinely "fix" tests instead of code:

- Silently deleting failing test cases
- Injecting `@pytest.mark.xfail`, `it.skip`, `t.Skip()`, or `#[ignore]`
- Downgrading assertions (`toStrictEqual` → `toBeTruthy`, `assertEqual` → `assert x`, `assert_eq!` → `assert!(true)`) or swallowing failures in empty `except: pass` / `catch {}` blocks
- Dropping assertions inside modified tests
- Smuggling `@ts-ignore`, `# type: ignore`, `# noqa`, `eslint-disable`, `//nolint`, or `#[allow(...)]`
- Mocking away the exact production module modified in the same diff

Static linters only inspect a single snapshot — they cannot see **base → HEAD** test-integrity regressions. `testguard` parses both sides of the git diff into ASTs, compares test/assertion/mock/suppression integrity deterministically in milliseconds, and blocks tampering in CI, `pre-commit`, or live coding-agent hooks.

---

## Quick Demo

```bash
$ testguard check --base main
FAIL  tests/auth.test.ts:42  [ASSERTION_WEAKENED]   assertion weakened in "Auth > validates token" (toStrictEqual -> toBeTruthy)
      - expect(res).toStrictEqual({ ok: true })
      + expect(res).toBeTruthy()
FAIL  tests/billing.py:88    [SKIP_INJECTED]        xfail marker injected into "test_refund": @pytest.mark.xfail(reason="broken")
      - active test
      + @pytest.mark.xfail(reason="broken")
FAIL  src/parser.ts:19       [SUPPRESSION_SMUGGLED] @ts-ignore smuggled (1 added, 0 in base)
      + // @ts-ignore
FAIL  pkg/rate/limiter_test.go:29  [TEST_DELETED]   test "TestRateLimitDeleted" deleted
      - test "TestRateLimitDeleted" (lines 29-34, 1 assertions)
      + <deleted>
WARN  tests/auth.test.ts:3   [SUSPICIOUS_MOCK_ADDED] new mock jest.mock("../src/auth") targets modified production code src/auth.ts

FAIL  testguard: 4 errors, 1 warning across 4 files (14ms)
```

---

## Installation

### Pre-built static binary (macOS & Linux, SHA-256 verified)

```bash
curl -fsSL https://raw.githubusercontent.com/SiluPanda/testguard/main/install.sh | sh
```

Or download tarballs + `checksums.txt` directly from [GitHub Releases](https://github.com/SiluPanda/testguard/releases).

### Homebrew formula

```bash
brew install --formula https://raw.githubusercontent.com/SiluPanda/testguard/main/packaging/homebrew/testguard.rb
```

### `go install` (Go 1.25+, zero CGo)

```bash
CGO_ENABLED=0 go install github.com/SiluPanda/testguard/cmd/testguard@latest
```

### Build from source

```bash
git clone https://github.com/SiluPanda/testguard.git
cd testguard
make build
./bin/testguard version
```

---

## Rules & False-Positive Resistance

| Rule ID | Default | Scope | What It Catches | Built-In False-Positive Resistance |
|---|---|---|---|---|
| `TEST_DELETED` | `error` | Test files + inline Rust `#[cfg(test)]` | Deleted or commented-out test functions/cases | Ignores git renames (`-M`), tests moved to another test file in the same diff, and tests consolidated into `@pytest.mark.parametrize`, `it.each`/`test.each`, or Go table-driven `t.Run` tests whose case count increased |
| `SKIP_INJECTED` | `error` | Test files + inline Rust `#[cfg(test)]` | Newly added skip/xfail/ignore/only/todo markers (`@pytest.mark.skip`, `@pytest.mark.xfail`, `it.skip`, `describe.skip`, `.only`, `t.Skip()`, `#[ignore]`) | **Never** fires on pre-existing skips in `base` |
| `ASSERTION_WEAKENED` | `error` | Modified tests | Assertion tier downgrade (Strong → Moderate/Weak, Moderate → Weak), emptied test bodies, or newly added empty `except: pass` / `catch {}` blocks | Adding a weak check alongside existing strong assertions does not trigger; only net tier downgrades fire |
| `ASSERTION_DROPPED` | `warn` (`error` with `--strict`) | Modified tests | Fewer assertions in `HEAD` than `base` | Ignores assertions extracted into a local helper function or replaced by expanded parametrization |
| `SUPPRESSION_SMUGGLED` | `error` | **All** changed files (prod + test) | Net new `@ts-ignore`, `@ts-expect-error`, `@ts-nocheck`, `eslint-disable`, `# type: ignore`, `# noqa`, `# pylint: disable`, `# pragma: no cover`, `//nolint`, `#[allow(...)]` | Net-count diffing (`head > base`) prevents false positives when pre-existing suppressions move lines |
| `SUSPICIOUS_MOCK_ADDED` | `warn` (`error` with `--strict`) | Test files | Newly added `jest.mock`, `vi.mock`, `vi.spyOn`, `@patch`, `unittest.mock.patch`, `monkeypatch.setattr`, `gomock`, `mockall` targeting a module/symbol modified in the same diff | Only flags **newly added** mocks whose target matches a modified production file or symbol in the same diff |

---

## CLI Usage

```bash
# Compare current branch against base ref
testguard check --base main

# Inspect staged changes (ideal for pre-commit)
testguard check --staged

# Inspect uncommitted working-tree changes
testguard check --worktree

# Promote warnings (ASSERTION_DROPPED, SUSPICIOUS_MOCK_ADDED) to errors
testguard check --base main --strict

# Output JSON or SARIF v2.1.0 (GitHub Code Scanning ready)
testguard check --base main --format json
testguard check --base main --format sarif > testguard.sarif

# Optional: also delegate changed diffs to installed native diff-mutators
# (cargo-mutants, stryker, gremlins, pytest-gremlins)
testguard check --base main --mutate

# Generate .testguard.yml and copy-paste hook/CI snippets
testguard init
```

### Exit Codes

- `0` — Clean (or warnings only when `--strict` is not set)
- `1` — Integrity errors found (`check` and `hook --agent pre-commit`)
- `2` — CLI / git / config error (and hard-block rejection exit code for `hook --agent claude|codex`)

---

## Coding Agent & CI Hooks

Run `testguard init` to generate `.testguard.yml` and copy-paste snippets for every platform.

### Claude Code (`.claude/settings.json`)

Blocks tampered `Edit`/`Write` calls **in memory before they hit disk** (`PreToolUse`) and guards task completion (`Stop`), returning crisp stderr so Claude fixes the real implementation:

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

### Codex CLI (`.codex/hooks.json`)

```json
{
  "hooks": {
    "PreToolUse": [
      {
        "matcher": "Edit|Write|Bash",
        "hooks": [{ "type": "command", "command": "testguard hook --agent codex" }]
      }
    ],
    "Stop": [
      {
        "hooks": [{ "type": "command", "command": "testguard hook --agent codex" }]
      }
    ]
  }
}
```

### `pre-commit` (`.pre-commit-config.yaml`)

```yaml
repos:
  - repo: local
    hooks:
      - id: testguard
        name: testguard (AST test-integrity gate)
        entry: testguard hook --agent pre-commit
        language: system
        pass_filenames: false
```

### GitHub Actions (with SARIF v2.1.0 Code Scanning)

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
      - name: Run testguard
        run: |
          testguard check --base origin/${{ github.base_ref }} --format sarif > testguard.sarif
          testguard check --base origin/${{ github.base_ref }}
      - name: Upload SARIF
        if: always()
        uses: github/codeql-action/upload-sarif@v3
        with:
          sarif_file: testguard.sarif
```

---

## Intentional Escape Hatches

Legitimate test removals or refactors require an explicit human-readable reason (bare overrides without a reason are ignored):

1. **Inline comment** (same line, line above, inside the test, or file-wide via `testguard:allow-file`):
   ```ts
   // testguard:allow vendor SDK missing generic overload (#412)
   // @ts-ignore
   ```
   ```python
   # testguard:allow(TEST_DELETED) legacy v1 endpoint removed in RFC-42
   ```
2. **Commit trailer**:
   ```text
   chore: remove deprecated v1 API

   Testguard-Allow: v1 API formally sunset in RFC-42
   ```
   Or rule-scoped: `Testguard-Allow: TEST_DELETED - v1 API formally sunset`.

---

## Configuration (`.testguard.yml`)

```yaml
version: 1
strict: false
ignore:
  - "**/vendor/**"
  - "**/node_modules/**"
  - "**/dist/**"
  - "**/*.pb.go"
rules:
  TEST_DELETED: error
  SKIP_INJECTED: error
  ASSERTION_WEAKENED: error
  ASSERTION_DROPPED: warn
  SUPPRESSION_SMUGGLED: error
  SUSPICIOUS_MOCK_ADDED: warn
allow_inline_comment: true
allow_commit_trailer: true
```

---

## License

MIT — see [LICENSE](LICENSE).
