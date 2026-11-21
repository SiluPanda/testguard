package mutate

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

// Status describes the outcome of delegating to a native diff-mutator.
type Status string

const (
	StatusPassed       Status = "passed"
	StatusFailed       Status = "failed"
	StatusNotInstalled Status = "skipped_not_installed"
)

// Result captures the outcome of running a single native diff-mutator.
type Result struct {
	Language    string `json:"language"`
	Tool        string `json:"tool"`
	Command     string `json:"command,omitempty"`
	Status      Status `json:"status"`
	DurationMs  int64  `json:"duration_ms"`
	Summary     string `json:"summary"`
	InstallHint string `json:"install_hint,omitempty"`
	Output      string `json:"output,omitempty"`
}

// Options configures optional diff-scoped mutation delegation.
type Options struct {
	RepoRoot  string
	BaseRef   string
	Languages []string
	Timeout   time.Duration
}

// Runner delegates diff-scoped mutation testing to installed native mutators.
type Runner struct {
	LookPath func(file string) (string, error)
	Exec     func(ctx context.Context, dir string, name string, args ...string) (string, error)
	FileStat func(name string) (os.FileInfo, error)
}

// DefaultRunner returns a Runner backed by the local OS and PATH.
func DefaultRunner() *Runner {
	return &Runner{
		LookPath: exec.LookPath,
		Exec:     defaultExec,
		FileStat: os.Stat,
	}
}

func defaultExec(ctx context.Context, dir, name string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Dir = dir
	var buf bytes.Buffer
	cmd.Stdout = &buf
	cmd.Stderr = &buf
	err := cmd.Run()
	return buf.String(), err
}

// Run detects and executes installed native diff-mutators for the given changed languages.
func (r *Runner) Run(ctx context.Context, opts Options) ([]Result, bool) {
	if r.LookPath == nil {
		r.LookPath = exec.LookPath
	}
	if r.Exec == nil {
		r.Exec = defaultExec
	}
	if r.FileStat == nil {
		r.FileStat = os.Stat
	}
	if opts.Timeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, opts.Timeout)
		defer cancel()
	}

	// Deduplicate JS/TS/TSX into a single stryker run.
	seenBucket := map[string]bool{}
	var results []Result
	allPassed := true

	for _, lang := range opts.Languages {
		bucket := normalizeLangBucket(lang)
		if bucket == "" || seenBucket[bucket] {
			continue
		}
		seenBucket[bucket] = true

		var res Result
		switch bucket {
		case "rust":
			res = r.runCargoMutants(ctx, opts)
		case "js_ts":
			res = r.runStryker(ctx, opts)
		case "go":
			res = r.runGremlins(ctx, opts)
		case "python":
			res = r.runPytestGremlins(ctx, opts)
		}
		if res.Status == StatusFailed {
			allPassed = false
		}
		results = append(results, res)
	}

	return results, allPassed
}

func normalizeLangBucket(lang string) string {
	switch strings.ToLower(lang) {
	case "typescript", "tsx", "javascript":
		return "js_ts"
	case "rust":
		return "rust"
	case "go":
		return "go"
	case "python":
		return "python"
	default:
		return ""
	}
}

func (r *Runner) runCargoMutants(ctx context.Context, opts Options) Result {
	res := Result{
		Language:    "rust",
		Tool:        "cargo-mutants",
		InstallHint: "cargo install --locked cargo-mutants",
	}
	if _, err := r.LookPath("cargo-mutants"); err != nil {
		res.Status = StatusNotInstalled
		res.Summary = "cargo-mutants not installed"
		return res
	}
	base := opts.BaseRef
	if base == "" || base == "<empty>" {
		base = "HEAD~1"
	}
	// Write diff to a temporary patch file for `cargo mutants --in-diff <file>`.
	diffOut, err := r.Exec(ctx, opts.RepoRoot, "git", "diff", base)
	if err != nil {
		res.Status = StatusFailed
		res.Summary = fmt.Sprintf("failed to produce diff for cargo-mutants: %v", err)
		res.Output = trimOutput(diffOut)
		return res
	}
	tmpFile, err := os.CreateTemp("", "testguard-mutants-*.diff")
	if err != nil {
		res.Status = StatusFailed
		res.Summary = fmt.Sprintf("failed to create diff temp file: %v", err)
		return res
	}
	defer os.Remove(tmpFile.Name())
	_, _ = tmpFile.WriteString(diffOut)
	_ = tmpFile.Close()

	res.Command = fmt.Sprintf("cargo mutants --in-diff %s", tmpFile.Name())
	start := time.Now()
	out, err := r.Exec(ctx, opts.RepoRoot, "cargo", "mutants", "--in-diff", tmpFile.Name())
	res.DurationMs = time.Since(start).Milliseconds()
	res.Output = trimOutput(out)
	if err != nil {
		res.Status = StatusFailed
		res.Summary = "mutants survived or cargo-mutants failed"
		return res
	}
	res.Status = StatusPassed
	res.Summary = "all diff mutants caught"
	return res
}

func (r *Runner) runStryker(ctx context.Context, opts Options) Result {
	res := Result{
		Language:    "ts/js",
		Tool:        "stryker",
		InstallHint: "npm install -D @stryker-mutator/core",
	}
	localBin := filepath.Join(opts.RepoRoot, "node_modules", ".bin", "stryker")
	bin := ""
	args := []string{}
	if _, err := r.FileStat(localBin); err == nil {
		bin = localBin
	} else if p, err := r.LookPath("stryker"); err == nil {
		bin = p
	}
	if bin == "" {
		res.Status = StatusNotInstalled
		res.Summary = "stryker not installed"
		return res
	}

	base := opts.BaseRef
	if base == "" || base == "<empty>" {
		base = "HEAD"
	}
	args = []string{"run", "--since", base}
	res.Command = fmt.Sprintf("stryker %s", strings.Join(args, " "))
	start := time.Now()
	out, err := r.Exec(ctx, opts.RepoRoot, bin, args...)
	res.DurationMs = time.Since(start).Milliseconds()
	res.Output = trimOutput(out)
	if err != nil {
		res.Status = StatusFailed
		res.Summary = "stryker reported surviving mutants or threshold failure"
		return res
	}
	res.Status = StatusPassed
	res.Summary = "stryker diff mutation threshold passed"
	return res
}

func (r *Runner) runGremlins(ctx context.Context, opts Options) Result {
	res := Result{
		Language:    "go",
		Tool:        "gremlins",
		InstallHint: "go install github.com/go-gremlins/gremlins/cmd/gremlins@latest",
	}
	bin, err := r.LookPath("gremlins")
	if err != nil {
		res.Status = StatusNotInstalled
		res.Summary = "gremlins not installed"
		return res
	}
	base := opts.BaseRef
	if base == "" || base == "<empty>" {
		base = "HEAD"
	}
	args := []string{"unleash", "--diff", base}
	res.Command = "gremlins " + strings.Join(args, " ")
	start := time.Now()
	out, err := r.Exec(ctx, opts.RepoRoot, bin, args...)
	res.DurationMs = time.Since(start).Milliseconds()
	res.Output = trimOutput(out)
	if err != nil {
		res.Status = StatusFailed
		res.Summary = "gremlins reported surviving mutants or error"
		return res
	}
	res.Status = StatusPassed
	res.Summary = "gremlins diff mutation check passed"
	return res
}

func (r *Runner) runPytestGremlins(ctx context.Context, opts Options) Result {
	res := Result{
		Language:    "python",
		Tool:        "pytest-gremlins",
		InstallHint: "pip install pytest-gremlins",
	}
	bin, err := r.LookPath("pytest")
	if err != nil {
		res.Status = StatusNotInstalled
		res.Summary = "pytest / pytest-gremlins not installed"
		return res
	}
	// Check if pytest-gremlins plugin is installed via `pytest --help`
	helpOut, _ := r.Exec(ctx, opts.RepoRoot, bin, "--help")
	if !strings.Contains(helpOut, "--gremlins") {
		res.Status = StatusNotInstalled
		res.Summary = "pytest-gremlins plugin not installed"
		return res
	}

	args := []string{"--gremlins"}
	res.Command = "pytest --gremlins"
	start := time.Now()
	out, err := r.Exec(ctx, opts.RepoRoot, bin, args...)
	res.DurationMs = time.Since(start).Milliseconds()
	res.Output = trimOutput(out)
	if err != nil {
		res.Status = StatusFailed
		res.Summary = "pytest-gremlins reported surviving mutants or failure"
		return res
	}
	res.Status = StatusPassed
	res.Summary = "pytest-gremlins mutation check passed"
	return res
}

func trimOutput(s string) string {
	s = strings.TrimSpace(s)
	if len(s) > 2000 {
		return s[:1997] + "..."
	}
	return s
}
