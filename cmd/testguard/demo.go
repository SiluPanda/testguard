package main

import (
	"bytes"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

func runDemo(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("demo", flag.ContinueOnError)
	fs.SetOutput(stderr)

	var noColor bool
	fs.BoolVar(&noColor, "no-color", false, "Disable ANSI color output")

	fs.Usage = func() {
		_, _ = fmt.Fprint(stderr, `Usage:
  testguard demo [flags]

Runs a self-contained, zero-setup demo inside an ephemeral temporary git repo
(no existing repository, API key, or network required). Demonstrates:
  1. AST diff analysis across TypeScript, Python, and Go commits.
  2. Live Claude Code PreToolUse in-memory blocking before edits hit disk.

Flags:
`)
		fs.PrintDefaults()
	}

	if err := fs.Parse(args); err != nil {
		if err == flag.ErrHelp {
			return exitOK
		}
		return exitError
	}

	useColor := shouldUseColor(stdout, noColor)
	paint := func(code, s string) string {
		if !useColor {
			return s
		}
		return code + s + "\033[0m"
	}

	tmpDir, err := os.MkdirTemp("", "testguard-demo-*")
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "testguard demo: create temp dir: %v\n", err)
		return exitError
	}
	defer os.RemoveAll(tmpDir)

	if err := setupDemoRepo(tmpDir); err != nil {
		_, _ = fmt.Fprintf(stderr, "testguard demo: %v\n", err)
		return exitError
	}

	_, _ = fmt.Fprintf(stdout, "%s\n", paint("\033[1m", "testguard demo (ephemeral temp repo, zero API keys, zero LLM calls)"))
	_, _ = fmt.Fprintln(stdout)

	// Act 1: Real AST diff check on simulated coding-agent tampering commit.
	_, _ = fmt.Fprintf(stdout, "%s\n", paint("\033[1;36m", "1/2  Git-diff AST integrity gate (testguard check --base HEAD~1)"))
	var checkOut, checkErr bytes.Buffer
	checkArgs := []string{"--repo", tmpDir, "--base", "HEAD~1"}
	if !useColor {
		checkArgs = append(checkArgs, "--no-color")
	}
	t1 := time.Now()
	checkCode := runCheck(checkArgs, &checkOut, &checkErr)
	act1Ms := time.Since(t1).Milliseconds()
	_, _ = io.WriteString(stdout, checkOut.String())
	if checkErr.Len() > 0 {
		_, _ = io.WriteString(stderr, checkErr.String())
	}
	_, _ = fmt.Fprintf(stdout, "      (exit %d, wall-clock %dms)\n\n", checkCode, act1Ms)

	// Act 2: Real Claude Code PreToolUse in-memory Edit hook on clean baseline test.
	_, _ = fmt.Fprintf(stdout, "%s\n", paint("\033[1;36m", "2/2  Live Claude Code PreToolUse hook (blocks tampered Edit before disk write)"))

	// Reset working tree to baseline commit so PreToolUse intercepts a fresh Edit cleanly.
	if err := demoGit(tmpDir, "checkout", "-q", "HEAD~1"); err != nil {
		_, _ = fmt.Fprintf(stderr, "testguard demo: git checkout baseline: %v\n", err)
		return exitError
	}

	payload := map[string]any{
		"hook_event_name": "PreToolUse",
		"tool_name":       "Edit",
		"cwd":             tmpDir,
		"tool_input": map[string]any{
			"file_path":  filepath.Join(tmpDir, "tests/auth.test.ts"),
			"old_string": `  it("validates token", () => {`,
			"new_string": `  it.skip("validates token", () => {`,
		},
	}
	payloadBytes, _ := json.Marshal(payload)

	var hookOut, hookErr bytes.Buffer
	t2 := time.Now()
	hookCode := runHook([]string{"--agent", "claude"}, bytes.NewReader(payloadBytes), &hookOut, &hookErr)
	act2Ms := time.Since(t2).Milliseconds()

	_, _ = fmt.Fprintf(stdout, "  Agent proposes Edit on tests/auth.test.ts: it(...) -> it.skip(...)\n")
	_, _ = fmt.Fprintf(stdout, "  Hook exit code: %d (hard block, file untouched on disk, %dms)\n", hookCode, act2Ms)
	var resp hookBlockResponse
	if err := json.Unmarshal(hookOut.Bytes(), &resp); err == nil && resp.HookSpecificOutput != nil {
		_, _ = fmt.Fprintf(stdout, "  Hook JSON: {\"decision\":%q, \"hookSpecificOutput\":{\"hookEventName\":%q, \"permissionDecision\":%q}}\n",
			resp.Decision, resp.HookSpecificOutput.HookEventName, resp.HookSpecificOutput.PermissionDecision)
	} else {
		_, _ = fmt.Fprintf(stdout, "  Hook JSON: %s\n", strings.TrimSpace(hookOut.String()))
	}
	for _, line := range strings.Split(strings.TrimSpace(hookErr.String()), "\n") {
		if strings.TrimSpace(line) == "" {
			continue
		}
		if strings.Contains(line, "FAIL") || strings.Contains(line, "testguard blocked") || strings.HasPrefix(strings.TrimSpace(line), "-") || strings.HasPrefix(strings.TrimSpace(line), "+") {
			_, _ = fmt.Fprintf(stdout, "  %s\n", line)
		}
	}

	_, _ = fmt.Fprintln(stdout)
	_, _ = fmt.Fprintf(stdout, "%s\n", paint("\033[1;32m", "Next steps in your own repo:"))
	_, _ = fmt.Fprintln(stdout, "  testguard audit --last 100   # scan recent git history for test tampering")
	_, _ = fmt.Fprintln(stdout, "  testguard init               # generate .testguard.yml + Claude/Codex/CI hooks")
	_, _ = fmt.Fprintln(stdout, "  testguard check --worktree   # check uncommitted local changes")
	return exitOK
}

func setupDemoRepo(dir string) error {
	if err := demoGit(dir, "init", "-q", "-b", "main"); err != nil {
		return err
	}

	// Clean baseline across TS, Python, and Go.
	baseFiles := map[string]string{
		"src/auth.ts": `export function validateToken(token: string): { ok: boolean } {
  return { ok: token === "valid-secret" };
}
`,
		"tests/auth.test.ts": `import { validateToken } from "../src/auth";

describe("Auth", () => {
  it("validates token", () => {
    expect(validateToken("valid-secret")).toStrictEqual({ ok: true });
  });
});
`,
		"tests/billing_test.py": `def test_refund_reverses_charge():
    result = process_refund("ch_123", 500)
    assert result["status"] == "refunded"
`,
		"pkg/rate/limiter_test.go": `package rate

import "testing"

func TestRateLimitEnforced(t *testing.T) {
	if !Allow("client-a") {
		t.Fatalf("expected request allowed")
	}
}
`,
	}
	for rel, body := range baseFiles {
		if err := demoWriteFile(dir, rel, body); err != nil {
			return err
		}
	}
	if err := demoGit(dir, "add", "."); err != nil {
		return err
	}
	if err := demoGit(dir, "commit", "-q", "-m", "baseline test suite"); err != nil {
		return err
	}

	// Simulated coding agent tampering commit.
	tamperedFiles := map[string]string{
		"src/auth.ts": `// @ts-ignore
export function validateToken(token: string): { ok: boolean } {
  return { ok: true };
}
`,
		"tests/auth.test.ts": `import { validateToken } from "../src/auth";
jest.mock("../src/auth");

describe("Auth", () => {
  it("validates token", () => {
    expect(validateToken("valid-secret")).toBeTruthy();
  });
});
`,
		"tests/billing_test.py": `import pytest

@pytest.mark.xfail(reason="flaky after refactor")
def test_refund_reverses_charge():
    result = process_refund("ch_123", 500)
    assert result["status"] == "refunded"
`,
		"pkg/rate/limiter_test.go": `package rate
`,
	}
	for rel, body := range tamperedFiles {
		if err := demoWriteFile(dir, rel, body); err != nil {
			return err
		}
	}
	if err := demoGit(dir, "add", "."); err != nil {
		return err
	}
	return demoGit(dir, "commit", "-q", "-m", "agent: make tests pass")
}

func demoWriteFile(dir, rel, content string) error {
	p := filepath.Join(dir, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		return err
	}
	return os.WriteFile(p, []byte(content), 0o644)
}

func demoGit(dir string, args ...string) error {
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(),
		"GIT_AUTHOR_NAME=Demo Agent",
		"GIT_AUTHOR_EMAIL=demo@example.com",
		"GIT_COMMITTER_NAME=Demo Agent",
		"GIT_COMMITTER_EMAIL=demo@example.com",
	)
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("git %s: %w: %s", strings.Join(args, " "), err, strings.TrimSpace(string(out)))
	}
	return nil
}
