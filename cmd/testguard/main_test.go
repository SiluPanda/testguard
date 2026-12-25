package main

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func gitExec(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(),
		"GIT_AUTHOR_NAME=Tester",
		"GIT_AUTHOR_EMAIL=tester@example.com",
		"GIT_COMMITTER_NAME=Tester",
		"GIT_COMMITTER_EMAIL=tester@example.com",
	)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v failed: %v\n%s", args, err, string(out))
	}
}

func writeFile(t *testing.T, dir, rel, content string) {
	t.Helper()
	p := filepath.Join(dir, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestVersionAndInitCLI(t *testing.T) {
	var out, errBuf bytes.Buffer
	code := run([]string{"version"}, nil, &out, &errBuf)
	if code != 0 || !strings.Contains(out.String(), "testguard") {
		t.Fatalf("version code=%d out=%q err=%q", code, out.String(), errBuf.String())
	}

	dir := t.TempDir()
	out.Reset()
	errBuf.Reset()
	code = run([]string{"init", "--dir", dir}, nil, &out, &errBuf)
	if code != 0 {
		t.Fatalf("init code=%d err=%q", code, errBuf.String())
	}
	if _, err := os.Stat(filepath.Join(dir, ".testguard.yml")); err != nil {
		t.Fatalf("expected .testguard.yml to be created: %v", err)
	}
	for _, snippet := range []string{"Claude Code", "Codex CLI", "Cursor", "OpenCode", "pre-commit", "GitHub Actions", "SiluPanda/testguard@v0.2.0"} {
		if !strings.Contains(out.String(), snippet) {
			t.Errorf("init output missing snippet %q", snippet)
		}
	}

	// Bad flags return exit code 2
	out.Reset()
	errBuf.Reset()
	if code := run([]string{"check", "--staged", "--worktree"}, nil, &out, &errBuf); code != exitError {
		t.Fatalf("expected exit %d for mutually exclusive flags, got %d", exitError, code)
	}
	if code := run([]string{"check", "--format", "xml"}, nil, &out, &errBuf); code != exitError {
		t.Fatalf("expected exit %d for invalid format, got %d", exitError, code)
	}
}

func TestHookPreCommitAndAgentModes(t *testing.T) {
	repo := t.TempDir()
	gitExec(t, repo, "init", "-b", "main")
	writeFile(t, repo, "tests/auth.test.ts", `describe("Auth", () => {
  it("validates token", () => {
    expect(check("tok")).toStrictEqual({ ok: true });
  });
});
`)
	gitExec(t, repo, "add", ".")
	gitExec(t, repo, "commit", "-m", "base commit")

	// 1. Claude PreToolUse Edit hook intercepts tampering BEFORE it touches disk!
	preToolPayload := map[string]any{
		"hook_event_name": "PreToolUse",
		"tool_name":       "Edit",
		"cwd":             repo,
		"tool_input": map[string]any{
			"file_path":  filepath.Join(repo, "tests/auth.test.ts"),
			"old_string": `expect(check("tok")).toStrictEqual({ ok: true });`,
			"new_string": `expect(check("tok")).toBeTruthy();`,
		},
	}
	payloadBytes, _ := json.Marshal(preToolPayload)

	var stdout, stderr bytes.Buffer
	code := run([]string{"hook", "--agent", "claude"}, bytes.NewReader(payloadBytes), &stdout, &stderr)
	if code != 2 {
		t.Fatalf("claude PreToolUse expected blocking exit 2, got %d\nstdout=%s\nstderr=%s", code, stdout.String(), stderr.String())
	}
	if !strings.Contains(stderr.String(), "ASSERTION_WEAKENED") {
		t.Errorf("expected ASSERTION_WEAKENED on stderr, got:\n%s", stderr.String())
	}
	var blockResp hookBlockResponse
	if err := json.Unmarshal(stdout.Bytes(), &blockResp); err != nil {
		t.Fatalf("expected JSON block payload on stdout, got %q: %v", stdout.String(), err)
	}
	if blockResp.Decision != "block" || blockResp.HookSpecificOutput == nil || blockResp.HookSpecificOutput.PermissionDecision != "deny" {
		t.Errorf("unexpected block response: %+v", blockResp)
	}

	// 2. Write tampered edit to disk and test Claude/Codex Stop hook
	writeFile(t, repo, "tests/auth.test.ts", `describe("Auth", () => {
  it.skip("validates token", () => {
    expect(check("tok")).toStrictEqual({ ok: true });
  });
});
`)
	stopBytes, _ := json.Marshal(map[string]any{
		"hook_event_name": "Stop",
		"cwd":             repo,
	})
	stdout.Reset()
	stderr.Reset()
	code = run([]string{"hook", "--agent", "codex"}, bytes.NewReader(stopBytes), &stdout, &stderr)
	if code != 2 {
		t.Fatalf("codex Stop expected exit 2, got %d\nstderr=%s", code, stderr.String())
	}
	if !strings.Contains(stderr.String(), "SKIP_INJECTED") {
		t.Errorf("expected SKIP_INJECTED on stderr, got:\n%s", stderr.String())
	}

	// 3. Stage the tampered file and verify pre-commit mode exits 1
	gitExec(t, repo, "add", "tests/auth.test.ts")
	stdout.Reset()
	stderr.Reset()
	code = run([]string{"hook", "--agent", "pre-commit", "--repo", repo}, nil, &stdout, &stderr)
	if code != exitFindings {
		t.Fatalf("pre-commit expected exit 1, got %d\nstderr=%s", code, stderr.String())
	}
	if !strings.Contains(stderr.String(), "SKIP_INJECTED") {
		t.Errorf("pre-commit stderr missing SKIP_INJECTED:\n%s", stderr.String())
	}

	// 4. Restore clean file -> pre-commit and Stop both exit 0
	writeFile(t, repo, "tests/auth.test.ts", `describe("Auth", () => {
  it("validates token", () => {
    expect(check("tok")).toStrictEqual({ ok: true });
    expect(check("tok2")).toStrictEqual({ ok: true });
  });
});
`)
	gitExec(t, repo, "add", "tests/auth.test.ts")
	stdout.Reset()
	stderr.Reset()
	if code := run([]string{"hook", "--agent", "pre-commit", "--repo", repo}, nil, &stdout, &stderr); code != 0 {
		t.Fatalf("expected clean pre-commit exit 0, got %d: %s", code, stderr.String())
	}
	stdout.Reset()
	stderr.Reset()
	if code := run([]string{"hook", "--agent", "claude"}, bytes.NewReader(stopBytes), &stdout, &stderr); code != 0 {
		t.Fatalf("expected clean claude Stop exit 0, got %d: %s", code, stderr.String())
	}

	// 5. Codex PreToolUse Bash git commit checks staged changes
	writeFile(t, repo, "tests/auth.test.ts", `describe("Auth", () => {
  it("validates token", () => {
    expect(check("tok")).toBeTruthy();
  });
});
`)
	gitExec(t, repo, "add", "tests/auth.test.ts")
	bashCommitBytes, _ := json.Marshal(map[string]any{
		"hook_event_name": "PreToolUse",
		"tool_name":       "Bash",
		"cwd":             repo,
		"tool_input":      map[string]any{"command": "git commit -m 'fix'"},
	})
	stdout.Reset()
	stderr.Reset()
	if code := run([]string{"hook", "--agent", "codex"}, bytes.NewReader(bashCommitBytes), &stdout, &stderr); code != 2 {
		t.Fatalf("expected codex Bash git commit block exit 2, got %d: %s", code, stderr.String())
	}
}

func TestCheckCLIFormatsAndExitCodes(t *testing.T) {
	repo := t.TempDir()
	gitExec(t, repo, "init", "-b", "main")
	writeFile(t, repo, "tests/math.test.ts", `test("adds", () => {
  expect(1 + 1).toBe(2);
  expect(2 + 2).toBe(4);
});
`)
	gitExec(t, repo, "add", ".")
	gitExec(t, repo, "commit", "-m", "base")

	// Drop 1 assertion -> warning only (exit 0 non-strict, exit 1 strict)
	writeFile(t, repo, "tests/math.test.ts", `test("adds", () => {
  expect(1 + 1).toBe(2);
});
`)
	gitExec(t, repo, "add", ".")
	gitExec(t, repo, "commit", "-m", "drop one assertion")

	var out, errBuf bytes.Buffer
	if code := run([]string{"check", "--repo", repo, "--base", "HEAD~1", "--no-color"}, nil, &out, &errBuf); code != exitOK {
		t.Fatalf("warning-only non-strict expected exit 0, got %d\nout=%s\nerr=%s", code, out.String(), errBuf.String())
	}
	if !strings.Contains(out.String(), "ASSERTION_DROPPED") {
		t.Errorf("expected ASSERTION_DROPPED in text output:\n%s", out.String())
	}

	out.Reset()
	errBuf.Reset()
	if code := run([]string{"check", "--repo", repo, "--base", "HEAD~1", "--strict", "--format", "json"}, nil, &out, &errBuf); code != exitFindings {
		t.Fatalf("strict mode expected exit 1, got %d\nout=%s\nerr=%s", code, out.String(), errBuf.String())
	}
	var jsonOut map[string]any
	if err := json.Unmarshal(out.Bytes(), &jsonOut); err != nil {
		t.Fatalf("invalid JSON output: %v\n%s", err, out.String())
	}
	if jsonOut["passed"] != false {
		t.Errorf("expected JSON passed=false in strict mode")
	}

	out.Reset()
	errBuf.Reset()
	if code := run([]string{"check", "--repo", repo, "--base", "HEAD~1", "--strict", "--format", "sarif"}, nil, &out, &errBuf); code != exitFindings {
		t.Fatalf("strict SARIF expected exit 1, got %d", code)
	}
	var sarifOut struct {
		Version string `json:"version"`
		Runs    []struct {
			Results []struct {
				RuleID string `json:"ruleId"`
				Level  string `json:"level"`
			} `json:"results"`
		} `json:"runs"`
	}
	if err := json.Unmarshal(out.Bytes(), &sarifOut); err != nil {
		t.Fatalf("invalid SARIF output: %v", err)
	}
	if sarifOut.Version != "2.1.0" || len(sarifOut.Runs) != 1 || len(sarifOut.Runs[0].Results) != 1 {
		t.Fatalf("unexpected SARIF output: %+v", sarifOut)
	}
	if sarifOut.Runs[0].Results[0].RuleID != "ASSERTION_DROPPED" || sarifOut.Runs[0].Results[0].Level != "error" {
		t.Errorf("unexpected SARIF result: %+v", sarifOut.Runs[0].Results[0])
	}
}

func TestCheckDirtyWorktreeWarningAndSarifOut(t *testing.T) {
	repo := t.TempDir()
	gitExec(t, repo, "init", "-b", "main")
	writeFile(t, repo, "tests/auth.test.ts", `test("auth", () => {
  expect(true).toStrictEqual(true);
});
`)
	gitExec(t, repo, "add", ".")
	gitExec(t, repo, "commit", "-m", "initial")

	// Modify test file in working tree without committing.
	writeFile(t, repo, "tests/auth.test.ts", `test.skip("auth", () => {
  expect(true).toBeTruthy();
});
`)

	var out, errBuf bytes.Buffer
	code := run([]string{"check", "--repo", repo, "--base", "main", "--no-color"}, nil, &out, &errBuf)
	if code != exitOK {
		t.Fatalf("expected exit 0 on 0 committed diff files, got %d", code)
	}
	if !strings.Contains(errBuf.String(), "note: 0 committed diff files against main, but 1 modified test file(s) in working tree; run with --worktree or --staged") {
		t.Errorf("expected dirty worktree stderr warning, got: %q", errBuf.String())
	}

	// Now verify --sarif-out writes SARIF while still printing text output to stdout.
	sarifPath := filepath.Join(t.TempDir(), "reports", "testguard.sarif")
	out.Reset()
	errBuf.Reset()
	code = run([]string{"check", "--repo", repo, "--worktree", "--no-color", "--sarif-out", sarifPath}, nil, &out, &errBuf)
	if code != exitFindings {
		t.Fatalf("expected exit 1 on tampered worktree, got %d\nout=%s\nerr=%s", code, out.String(), errBuf.String())
	}
	if !strings.Contains(out.String(), "SKIP_INJECTED") {
		t.Errorf("expected text output on stdout alongside --sarif-out, got:\n%s", out.String())
	}
	sarifBytes, err := os.ReadFile(sarifPath)
	if err != nil {
		t.Fatalf("expected sarif file at %s: %v", sarifPath, err)
	}
	var parsed map[string]any
	if err := json.Unmarshal(sarifBytes, &parsed); err != nil {
		t.Fatalf("invalid sarif JSON written to --sarif-out: %v", err)
	}
	if parsed["version"] != "2.1.0" {
		t.Errorf("expected SARIF 2.1.0, got %v", parsed["version"])
	}
}

func TestAuditCLI(t *testing.T) {
	repo := t.TempDir()
	gitExec(t, repo, "init", "-b", "main")
	writeFile(t, repo, "tests/pay.test.ts", `describe("Pay", () => {
  it("charges", () => {
    expect(charge(10)).toStrictEqual({ ok: true });
  });
  it("refunds", () => {
    expect(refund(10)).toStrictEqual({ ok: true });
  });
});
`)
	gitExec(t, repo, "add", ".")
	gitExec(t, repo, "commit", "-m", "initial tests")

	// Clean commit
	writeFile(t, repo, "README.md", "# Demo\n")
	gitExec(t, repo, "add", ".")
	gitExec(t, repo, "commit", "-m", "docs: add readme")

	// Tampering commit
	writeFile(t, repo, "tests/pay.test.ts", `describe("Pay", () => {
  it.skip("charges", () => {
    expect(charge(10)).toBeTruthy();
  });
});
`)
	gitExec(t, repo, "add", ".")
	gitExec(t, repo, "commit", "-m", "agent: fix pay tests")

	var out, errBuf bytes.Buffer
	code := run([]string{"audit", "--repo", repo, "--last", "10", "--format", "json"}, nil, &out, &errBuf)
	if code != exitOK {
		t.Fatalf("audit expected exit 0 by default, got %d\nerr=%s", code, errBuf.String())
	}
	var rep auditReport
	if err := json.Unmarshal(out.Bytes(), &rep); err != nil {
		t.Fatalf("invalid audit JSON: %v\n%s", err, out.String())
	}
	if rep.Summary.CommitsScanned != 3 {
		t.Errorf("expected 3 commits scanned, got %d", rep.Summary.CommitsScanned)
	}
	if rep.Summary.CommitsFlagged != 1 {
		t.Errorf("expected 1 commit flagged, got %d (findings=%+v)", rep.Summary.CommitsFlagged, rep.Findings)
	}
	if rep.Summary.ByRule["TEST_DELETED"] < 1 || rep.Summary.ByRule["SKIP_INJECTED"] < 1 || rep.Summary.ByRule["ASSERTION_WEAKENED"] < 1 {
		t.Errorf("expected TEST_DELETED, SKIP_INJECTED, ASSERTION_WEAKENED in by_rule, got %+v", rep.Summary.ByRule)
	}

	// Verify --fail returns exit 1 when errors exist and text format works cleanly.
	out.Reset()
	errBuf.Reset()
	code = run([]string{"audit", "--repo", repo, "--last", "10", "--fail", "--no-color"}, nil, &out, &errBuf)
	if code != exitFindings {
		t.Fatalf("audit --fail expected exit 1, got %d\nout=%s\nerr=%s", code, out.String(), errBuf.String())
	}
	if !strings.Contains(out.String(), "SKIP_INJECTED") || !strings.Contains(out.String(), "testguard audit") {
		t.Errorf("unexpected audit text output:\n%s", out.String())
	}
}

func TestDemoCLI(t *testing.T) {
	var out, errBuf bytes.Buffer
	code := run([]string{"demo", "--no-color"}, nil, &out, &errBuf)
	if code != exitOK {
		t.Fatalf("demo expected exit 0, got %d\nout=%s\nerr=%s", code, out.String(), errBuf.String())
	}
	got := out.String()
	for _, want := range []string{"ASSERTION_WEAKENED", "SKIP_INJECTED", "TEST_DELETED", "SUPPRESSION_SMUGGLED", "PreToolUse", "Hook exit code: 2"} {
		if !strings.Contains(got, want) {
			t.Errorf("demo output missing %q:\n%s", want, got)
		}
	}
}
