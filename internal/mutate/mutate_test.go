package mutate

import (
	"context"
	"errors"
	"os"
	"testing"
)

func TestRunnerDelegationAndNotInstalled(t *testing.T) {
	r := &Runner{
		LookPath: func(file string) (string, error) {
			switch file {
			case "gremlins", "pytest":
				return "/usr/local/bin/" + file, nil
			default:
				return "", errors.New("not found")
			}
		},
		FileStat: func(name string) (os.FileInfo, error) {
			return nil, os.ErrNotExist
		},
		Exec: func(_ context.Context, _ string, name string, args ...string) (string, error) {
			if name == "/usr/local/bin/gremlins" {
				return "All mutants killed", nil
			}
			if name == "/usr/local/bin/pytest" && len(args) == 1 && args[0] == "--help" {
				return "options:\n  --gremlins  Enable mutation testing", nil
			}
			if name == "/usr/local/bin/pytest" && len(args) == 1 && args[0] == "--gremlins" {
				return "1 mutant survived", errors.New("exit status 1")
			}
			return "", nil
		},
	}

	results, passed := r.Run(context.Background(), Options{
		RepoRoot:  t.TempDir(),
		BaseRef:   "main",
		Languages: []string{"go", "python", "typescript", "tsx", "rust"},
	})
	if passed {
		t.Fatalf("expected passed=false because pytest-gremlins failed")
	}
	// typescript + tsx should deduplicate into 1 js_ts bucket -> 4 total results
	if len(results) != 4 {
		t.Fatalf("got %d results, want 4: %+v", len(results), results)
	}

	byTool := map[string]Result{}
	for _, res := range results {
		byTool[res.Tool] = res
	}
	if byTool["gremlins"].Status != StatusPassed {
		t.Errorf("gremlins status = %q, want passed", byTool["gremlins"].Status)
	}
	if byTool["pytest-gremlins"].Status != StatusFailed {
		t.Errorf("pytest-gremlins status = %q, want failed", byTool["pytest-gremlins"].Status)
	}
	if byTool["stryker"].Status != StatusNotInstalled {
		t.Errorf("stryker status = %q, want skipped_not_installed", byTool["stryker"].Status)
	}
	if byTool["cargo-mutants"].Status != StatusNotInstalled {
		t.Errorf("cargo-mutants status = %q, want skipped_not_installed", byTool["cargo-mutants"].Status)
	}
}
