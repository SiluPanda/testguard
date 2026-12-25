---
name: testguard
description: Deterministic AST git-diff integrity gate for AI coding agents. Use to verify local edits before finishing a task, audit recent commits for test tampering, and resolve PreToolUse blocks without weakening tests or smuggling lint suppressions.
---

# testguard Agent Skill

`testguard` parses `base` and `HEAD` ASTs across TypeScript/TSX/JavaScript, Python, Go, and Rust in a single static binary with zero LLM calls and blocks six test-integrity regressions:

- `TEST_DELETED`: deleted or commented-out test cases (ignoring git renames, moved tests, and expanded parametrization).
- `SKIP_INJECTED`: newly added `it.skip`, `@pytest.mark.xfail`, `t.Skip()`, or `#[ignore]` markers.
- `ASSERTION_WEAKENED`: assertion tier downgrades (`toStrictEqual` -> `toBeTruthy`, `assertEqual` -> `assert x`) or empty `catch {}` / `except: pass` blocks.
- `ASSERTION_DROPPED`: net reduction in assertions inside a modified test.
- `SUPPRESSION_SMUGGLED`: net new `@ts-ignore`, `# type: ignore`, `# noqa`, `eslint-disable`, `//nolint`, or `#[allow(...)]`.
- `SUSPICIOUS_MOCK_ADDED`: newly added mock targeting a production module modified in the same diff.

## When to Run

1. **Before finishing any coding task:**
   ```bash
   testguard check --worktree
   ```
2. **Before committing staged changes:**
   ```bash
   testguard check --staged
   ```
3. **To inspect a repository's recent history for past test tampering:**
   ```bash
   testguard audit --last 100
   ```

## How to Respond When Blocked

If `testguard hook` blocks an `Edit`, `Write`, or `Stop` action (exit code `2`):

1. Do **not** retry the same skip, weakened assertion, or suppression comment.
2. Fix the underlying production code so the existing strong test passes.
3. Only add an explicit override when the user explicitly asked to remove or relax a test:
   - Inline comment with a real reason: `// testguard:allow <reason>` or `# testguard:allow <reason>`
   - Or commit trailer: `Testguard-Allow: <reason>`

## Setup in a Repo

```bash
testguard init
```
