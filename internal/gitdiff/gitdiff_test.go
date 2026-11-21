package gitdiff

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

func runGit(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(),
		"GIT_AUTHOR_NAME=Test",
		"GIT_AUTHOR_EMAIL=test@example.com",
		"GIT_COMMITTER_NAME=Test",
		"GIT_COMMITTER_EMAIL=test@example.com",
	)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v failed: %v\n%s", args, err, string(out))
	}
}

func writeRepoFile(t *testing.T, dir, rel, content string) {
	t.Helper()
	full := filepath.Join(dir, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestCollectRefStagedWorktreeAndTrailers(t *testing.T) {
	repo := t.TempDir()
	runGit(t, repo, "init", "-b", "main")
	writeRepoFile(t, repo, "src/auth.ts", "export function login() { return true; }\n")
	writeRepoFile(t, repo, "tests/auth.test.ts", "test('a', () => { expect(1).toBe(1); });\n")
	runGit(t, repo, "add", ".")
	runGit(t, repo, "commit", "-m", "initial commit")

	// Commit 2: modify auth.test.ts and rename auth.ts -> auth2.ts, with commit trailer
	writeRepoFile(t, repo, "tests/auth.test.ts", "test('a', () => {\n  // @ts-ignore\n  expect(1).toBeTruthy();\n});\n")
	runGit(t, repo, "mv", "src/auth.ts", "src/auth2.ts")
	runGit(t, repo, "add", ".")
	runGit(t, repo, "commit", "-m", "refactor tests\n\nTestguard-Allow: ASSERTION_WEAKENED - intentional test rewrite")

	res, err := Collect(Options{RepoDir: repo, Mode: ModeRef, BaseRef: "HEAD~1"})
	if err != nil {
		t.Fatalf("Collect ref failed: %v", err)
	}
	if len(res.Files) != 2 {
		t.Fatalf("got %d files, want 2: %+v", len(res.Files), res.Files)
	}
	foundRename := false
	foundMod := false
	for _, f := range res.Files {
		if f.Status == StatusRenamed && f.OldPath == "src/auth.ts" && f.NewPath == "src/auth2.ts" {
			foundRename = true
		}
		if f.Status == StatusModified && f.NewPath == "tests/auth.test.ts" {
			foundMod = true
			if !f.AddedLines[2] {
				t.Errorf("expected line 2 in AddedLines, got %+v", f.AddedLines)
			}
			if len(f.BaseContent) == 0 || len(f.HeadContent) == 0 {
				t.Errorf("expected non-empty base and head content")
			}
		}
	}
	if !foundRename || !foundMod {
		t.Fatalf("foundRename=%v foundMod=%v files=%+v", foundRename, foundMod, res.Files)
	}
	if len(res.CommitAllows) != 1 || res.CommitAllows[0].RuleID != "ASSERTION_WEAKENED" {
		t.Fatalf("commit allows = %+v", res.CommitAllows)
	}

	// Test staged mode
	writeRepoFile(t, repo, "tests/auth.test.ts", "test('a', () => { expect(2).toBe(2); });\n")
	runGit(t, repo, "add", "tests/auth.test.ts")
	stagedRes, err := Collect(Options{RepoDir: repo, Mode: ModeStaged})
	if err != nil {
		t.Fatalf("Collect staged failed: %v", err)
	}
	if len(stagedRes.Files) != 1 || stagedRes.Files[0].NewPath != "tests/auth.test.ts" {
		t.Fatalf("staged files = %+v", stagedRes.Files)
	}

	// Test worktree mode including untracked file
	writeRepoFile(t, repo, "tests/new.test.ts", "test('new', () => { expect(1).toBe(1); });\n")
	wtRes, err := Collect(Options{RepoDir: repo, Mode: ModeWorktree})
	if err != nil {
		t.Fatalf("Collect worktree failed: %v", err)
	}
	if len(wtRes.Files) != 2 {
		t.Fatalf("worktree files = %d, want 2: %+v", len(wtRes.Files), wtRes.Files)
	}
}
