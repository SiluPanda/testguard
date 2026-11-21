package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/testguard/testguard/internal/config"
	"github.com/testguard/testguard/internal/gitdiff"
	"github.com/testguard/testguard/internal/mutate"
	"github.com/testguard/testguard/internal/report"
	"github.com/testguard/testguard/internal/rules"
)

func runCheck(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("check", flag.ContinueOnError)
	fs.SetOutput(stderr)

	var (
		baseRef    string
		staged     bool
		worktree   bool
		configPath string
		format     string
		strict     bool
		doMutate   bool
		noColor    bool
		repoDir    string
	)

	fs.StringVar(&baseRef, "base", "", "Base git ref to diff against (e.g., main, origin/main, HEAD~1)")
	fs.BoolVar(&staged, "staged", false, "Inspect staged git index changes against HEAD")
	fs.BoolVar(&worktree, "worktree", false, "Inspect working tree changes against HEAD (or --base)")
	fs.StringVar(&configPath, "config", "", "Path to .testguard.yml config file")
	fs.StringVar(&format, "format", "text", "Output format: text | json | sarif")
	fs.BoolVar(&strict, "strict", false, "Promote warnings (ASSERTION_DROPPED, SUSPICIOUS_MOCK_ADDED) to errors")
	fs.BoolVar(&doMutate, "mutate", false, "Delegate changed files to installed native diff-mutators (cargo-mutants, stryker, gremlins, pytest-gremlins)")
	fs.BoolVar(&noColor, "no-color", false, "Disable ANSI color output")
	fs.StringVar(&repoDir, "repo", "", "Path to git repository (defaults to current working directory)")

	fs.Usage = func() {
		_, _ = fmt.Fprint(stderr, `Usage:
  testguard check [flags]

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

	if staged && worktree {
		_, _ = fmt.Fprintln(stderr, "testguard: --staged and --worktree are mutually exclusive")
		return exitError
	}

	format = strings.ToLower(strings.TrimSpace(format))
	switch format {
	case "text", "json", "sarif":
	default:
		_, _ = fmt.Fprintf(stderr, "testguard: unsupported format %q (expected text, json, or sarif)\n", format)
		return exitError
	}

	mode := gitdiff.ModeAuto
	switch {
	case staged:
		mode = gitdiff.ModeStaged
	case worktree:
		mode = gitdiff.ModeWorktree
	case baseRef != "":
		mode = gitdiff.ModeRef
	}

	// Pre-load config from cwd/repoDir if baseRef wasn't passed explicitly so config.base can take effect.
	cfgDir := repoDir
	if cfgDir == "" {
		cfgDir, _ = os.Getwd()
	}
	prelimCfg, err := config.Load(cfgDir, configPath)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "testguard: %v\n", err)
		return exitError
	}
	if baseRef == "" && mode == gitdiff.ModeAuto && prelimCfg.Base != "" {
		baseRef = prelimCfg.Base
		mode = gitdiff.ModeRef
	}

	diffRes, err := gitdiff.Collect(gitdiff.Options{
		RepoDir: repoDir,
		Mode:    mode,
		BaseRef: baseRef,
	})
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "testguard: %v\n", err)
		return exitError
	}

	// Reload config from resolved git repo root if different from cwd.
	cfg := prelimCfg
	if diffRes.RepoRoot != "" && diffRes.RepoRoot != cfgDir && configPath == "" {
		if rootCfg, err := config.Load(diffRes.RepoRoot, ""); err == nil {
			cfg = rootCfg
		}
	}

	checkRes, err := rules.Evaluate(diffRes, rules.EvaluateOptions{
		Config: cfg,
		Strict: strict,
	})
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "testguard: %v\n", err)
		return exitError
	}

	var mutResults []mutate.Result
	mutPassed := true
	if doMutate && len(checkRes.Languages) > 0 {
		runner := mutate.DefaultRunner()
		mutResults, mutPassed = runner.Run(context.Background(), mutate.Options{
			RepoRoot:  diffRes.RepoRoot,
			BaseRef:   diffRes.BaseRef,
			Languages: checkRes.Languages,
			Timeout:   5 * time.Minute,
		})
	}

	repOpts := report.Options{
		Version:   Version,
		Color:     shouldUseColor(stdout, noColor),
		Mutations: mutResults,
	}

	switch format {
	case "text":
		err = report.WriteText(stdout, checkRes, repOpts)
	case "json":
		err = report.WriteJSON(stdout, checkRes, repOpts)
	case "sarif":
		err = report.WriteSARIF(stdout, checkRes, repOpts)
	}
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "testguard: write report: %v\n", err)
		return exitError
	}

	if !checkRes.Passed || !mutPassed {
		return exitFindings
	}
	return exitOK
}

func shouldUseColor(w io.Writer, noColor bool) bool {
	if noColor || os.Getenv("NO_COLOR") != "" || os.Getenv("TERM") == "dumb" {
		return false
	}
	f, ok := w.(*os.File)
	if !ok {
		return false
	}
	info, err := f.Stat()
	if err != nil {
		return false
	}
	return (info.Mode() & os.ModeCharDevice) != 0
}
