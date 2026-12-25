package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/SiluPanda/testguard/internal/analyzer"
	"github.com/SiluPanda/testguard/internal/config"
	"github.com/SiluPanda/testguard/internal/gitdiff"
	"github.com/SiluPanda/testguard/internal/rules"
)

type auditFinding struct {
	Commit   string          `json:"commit"`
	ShortSHA string          `json:"short_sha"`
	Date     string          `json:"date"`
	Author   string          `json:"author"`
	Subject  string          `json:"subject"`
	RuleID   string          `json:"rule_id"`
	Severity config.Severity `json:"severity"`
	File     string          `json:"file"`
	Line     int             `json:"line,omitempty"`
	Message  string          `json:"message"`
	Before   string          `json:"before,omitempty"`
	After    string          `json:"after,omitempty"`
}

type auditSummary struct {
	CommitsScanned     int            `json:"commits_scanned"`
	CommitsWithChanges int            `json:"commits_with_supported_changes"`
	CommitsFlagged     int            `json:"commits_flagged"`
	CommitsWithErrors  int            `json:"commits_with_errors"`
	Errors             int            `json:"errors"`
	Warnings           int            `json:"warnings"`
	AllowedOverrides   int            `json:"allowed_overrides"`
	ByRule             map[string]int `json:"by_rule"`
	DurationMs         int64          `json:"duration_ms"`
	PerCommitMsP50     float64        `json:"per_commit_ms_p50"`
	PerCommitMsP95     float64        `json:"per_commit_ms_p95"`
}

type auditReport struct {
	Version  string         `json:"version"`
	Repo     string         `json:"repo"`
	Branch   string         `json:"branch"`
	Since    string         `json:"since,omitempty"`
	Strict   bool           `json:"strict"`
	Summary  auditSummary   `json:"summary"`
	Findings []auditFinding `json:"findings"`
}

func runAudit(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("audit", flag.ContinueOnError)
	fs.SetOutput(stderr)

	var (
		last        int
		since       string
		branch      string
		format      string
		strict      bool
		failOnError bool
		maxFindings int
		configPath  string
		repoDir     string
		noColor     bool
	)

	fs.IntVar(&last, "last", 0, "Maximum number of non-merge commits to scan (default 100 when --since is unset)")
	fs.StringVar(&since, "since", "", "Scan commits since date or shorthand (e.g., 30d, 2w, 2026-01-01)")
	fs.StringVar(&branch, "branch", "HEAD", "Git ref or branch to audit")
	fs.StringVar(&format, "format", "text", "Output format: text | json")
	fs.BoolVar(&strict, "strict", false, "Promote warnings (ASSERTION_DROPPED, SUSPICIOUS_MOCK_ADDED) to errors")
	fs.BoolVar(&failOnError, "fail", false, "Exit 1 if any error-level findings are discovered")
	fs.IntVar(&maxFindings, "max-findings", 0, "Limit findings printed in text output (0 = show all)")
	fs.StringVar(&configPath, "config", "", "Path to .testguard.yml config file")
	fs.StringVar(&repoDir, "repo", "", "Path to git repository (defaults to current working directory)")
	fs.BoolVar(&noColor, "no-color", false, "Disable ANSI color output")

	fs.Usage = func() {
		_, _ = fmt.Fprint(stderr, `Usage:
  testguard audit [flags]

Scans historical non-merge git commits for test deletions, injected skips,
weakened assertions, smuggled suppressions, and suspicious mocks.

Examples:
  testguard audit --last 100
  testguard audit --since 30d --format json
  testguard audit --last 50 --strict --fail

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

	format = strings.ToLower(strings.TrimSpace(format))
	switch format {
	case "text", "json":
	default:
		_, _ = fmt.Fprintf(stderr, "testguard audit: unsupported format %q (expected text or json)\n", format)
		return exitError
	}

	totalStart := time.Now()

	cfgDir := repoDir
	if cfgDir == "" {
		cfgDir, _ = os.Getwd()
	}
	cfg, err := config.Load(cfgDir, configPath)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "testguard audit: %v\n", err)
		return exitError
	}

	col, err := gitdiff.CollectAudit(gitdiff.AuditOptions{
		RepoDir: repoDir,
		Last:    last,
		Since:   since,
		Branch:  branch,
		IncludePath: func(p string) bool {
			if cfg.IsIgnored(p) {
				return false
			}
			return analyzer.DetectLanguage(p) != analyzer.LangUnknown
		},
	})
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "testguard audit: %v\n", err)
		return exitError
	}

	// Reload config from resolved git repo root if different from cwd.
	if col.RepoRoot != "" && col.RepoRoot != cfgDir && configPath == "" {
		if rootCfg, err := config.Load(col.RepoRoot, ""); err == nil {
			cfg = rootCfg
		}
	}

	type commitEval struct {
		commit   gitdiff.AuditCommit
		res      *rules.CheckResult
		elapsed  float64
		evalErr  error
	}

	evals := make([]commitEval, len(col.Commits))
	workers := runtime.NumCPU()
	if workers > 8 {
		workers = 8
	}
	if workers < 1 {
		workers = 1
	}
	if len(col.Commits) < workers {
		workers = len(col.Commits)
	}

	if workers > 0 {
		jobs := make(chan int, len(col.Commits))
		var wg sync.WaitGroup
		for w := 0; w < workers; w++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				for idx := range jobs {
					c := col.Commits[idx]
					t0 := time.Now()
					res, evalErr := rules.Evaluate(c.Diff, rules.EvaluateOptions{
						Config: cfg,
						Strict: strict,
					})
					evals[idx] = commitEval{
						commit:  c,
						res:     res,
						elapsed: float64(time.Since(t0).Microseconds()) / 1000.0,
						evalErr: evalErr,
					}
				}
			}()
		}
		for i := range col.Commits {
			jobs <- i
		}
		close(jobs)
		wg.Wait()
	}

	rep := auditReport{
		Version:  Version,
		Repo:     filepath.Base(col.RepoRoot),
		Branch:   col.Branch,
		Since:    gitdiff.NormalizeSince(since),
		Strict:   strict,
		Findings: []auditFinding{},
		Summary: auditSummary{
			CommitsScanned:     col.CommitsScanned,
			CommitsWithChanges: len(col.Commits),
			ByRule:             map[string]int{},
		},
	}

	perCommitMs := make([]float64, 0, len(evals))
	for _, ev := range evals {
		if ev.evalErr != nil {
			_, _ = fmt.Fprintf(stderr, "testguard audit: evaluate %s: %v\n", ev.commit.ShortSHA, ev.evalErr)
			return exitError
		}
		perCommitMs = append(perCommitMs, ev.elapsed)
		rep.Summary.AllowedOverrides += ev.res.Summary.AllowedOverrides
		if len(ev.res.Findings) == 0 {
			continue
		}
		rep.Summary.CommitsFlagged++
		if ev.res.Summary.Errors > 0 {
			rep.Summary.CommitsWithErrors++
		}
		rep.Summary.Errors += ev.res.Summary.Errors
		rep.Summary.Warnings += ev.res.Summary.Warnings

		for _, f := range ev.res.Findings {
			rep.Summary.ByRule[f.RuleID]++
			rep.Findings = append(rep.Findings, auditFinding{
				Commit:   ev.commit.SHA,
				ShortSHA: ev.commit.ShortSHA,
				Date:     ev.commit.Date,
				Author:   ev.commit.Author,
				Subject:  ev.commit.Subject,
				RuleID:   f.RuleID,
				Severity: f.Severity,
				File:     f.File,
				Line:     f.Line,
				Message:  f.Message,
				Before:   f.Before,
				After:    f.After,
			})
		}
	}

	rep.Summary.DurationMs = time.Since(totalStart).Milliseconds()
	rep.Summary.PerCommitMsP50 = percentileFloat(perCommitMs, 50)
	rep.Summary.PerCommitMsP95 = percentileFloat(perCommitMs, 95)

	switch format {
	case "json":
		enc := json.NewEncoder(stdout)
		enc.SetIndent("", "  ")
		if err := enc.Encode(rep); err != nil {
			_, _ = fmt.Fprintf(stderr, "testguard audit: write json: %v\n", err)
			return exitError
		}
	case "text":
		writeAuditText(stdout, &rep, shouldUseColor(stdout, noColor), maxFindings)
	}

	if failOnError && rep.Summary.Errors > 0 {
		return exitFindings
	}
	return exitOK
}

func writeAuditText(w io.Writer, rep *auditReport, color bool, maxFindings int) {
	const (
		ansiReset  = "\033[0m"
		ansiBold   = "\033[1m"
		ansiDim    = "\033[2m"
		ansiRed    = "\033[31m"
		ansiGreen  = "\033[32m"
		ansiYellow = "\033[33m"
		ansiCyan   = "\033[36m"
	)
	paint := func(code, s string) string {
		if !color {
			return s
		}
		return code + s + ansiReset
	}

	printed := 0
	for _, f := range rep.Findings {
		if maxFindings > 0 && printed >= maxFindings {
			break
		}
		badge := paint(ansiBold+ansiRed, "FAIL")
		if f.Severity == config.SeverityWarn {
			badge = paint(ansiBold+ansiYellow, "WARN")
		}
		loc := f.File
		if f.Line > 0 {
			loc = fmt.Sprintf("%s:%d", f.File, f.Line)
		}
		subj := f.Subject
		if len(subj) > 64 {
			subj = subj[:61] + "..."
		}

		_, _ = fmt.Fprintf(w, "%s  %s  %s  %s  %s\n",
			badge,
			paint(ansiYellow, f.ShortSHA),
			paint(ansiDim, f.Date),
			paint(ansiBold, loc),
			paint(ansiCyan, "["+f.RuleID+"]"),
		)
		_, _ = fmt.Fprintf(w, "      %s (%s: %s)\n", f.Message, f.Author, subj)
		if f.Before != "" {
			_, _ = fmt.Fprintf(w, "      %s %s\n", paint(ansiRed, "-"), paint(ansiDim, f.Before))
		}
		if f.After != "" {
			_, _ = fmt.Fprintf(w, "      %s %s\n", paint(ansiGreen, "+"), paint(ansiDim, f.After))
		}
		printed++
	}

	if maxFindings > 0 && len(rep.Findings) > maxFindings {
		_, _ = fmt.Fprintf(w, "\n... %d additional finding(s) omitted (pass --max-findings 0 or --format json to view all)\n", len(rep.Findings)-maxFindings)
	}

	if len(rep.Findings) > 0 {
		_, _ = fmt.Fprintln(w)
	}

	statusBadge := paint(ansiBold+ansiGreen, "CLEAN")
	if rep.Summary.Errors > 0 {
		statusBadge = paint(ansiBold+ansiRed, "FLAGS")
	} else if rep.Summary.Warnings > 0 {
		statusBadge = paint(ansiBold+ansiYellow, "WARNS")
	}

	_, _ = fmt.Fprintf(w, "%s  testguard audit (%s): scanned %d commits (%d with supported code), %d flagged (%d errors, %d warnings) in %dms\n",
		statusBadge,
		rep.Repo,
		rep.Summary.CommitsScanned,
		rep.Summary.CommitsWithChanges,
		rep.Summary.CommitsFlagged,
		rep.Summary.Errors,
		rep.Summary.Warnings,
		rep.Summary.DurationMs,
	)

	if len(rep.Summary.ByRule) > 0 {
		keys := make([]string, 0, len(rep.Summary.ByRule))
		for k := range rep.Summary.ByRule {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		parts := make([]string, 0, len(keys))
		for _, k := range keys {
			parts = append(parts, fmt.Sprintf("%s=%d", k, rep.Summary.ByRule[k]))
		}
		_, _ = fmt.Fprintf(w, "      rules: %s\n", strings.Join(parts, ", "))
	}
}

func percentileFloat(vals []float64, p float64) float64 {
	if len(vals) == 0 {
		return 0
	}
	cp := make([]float64, len(vals))
	copy(cp, vals)
	sort.Float64s(cp)
	idx := int(math.Ceil((p/100.0)*float64(len(cp)))) - 1
	if idx < 0 {
		idx = 0
	}
	if idx >= len(cp) {
		idx = len(cp) - 1
	}
	return math.Round(cp[idx]*100) / 100
}
