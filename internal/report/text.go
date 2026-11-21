package report

import (
	"fmt"
	"io"
	"strings"

	"github.com/testguard/testguard/internal/config"
	"github.com/testguard/testguard/internal/mutate"
	"github.com/testguard/testguard/internal/rules"
)

// Options controls report formatting.
type Options struct {
	Version   string
	Color     bool
	Mutations []mutate.Result
}

const (
	ansiReset  = "\033[0m"
	ansiBold   = "\033[1m"
	ansiDim    = "\033[2m"
	ansiRed    = "\033[31m"
	ansiGreen  = "\033[32m"
	ansiYellow = "\033[33m"
	ansiCyan   = "\033[36m"
)

// WriteText writes a crisp, human-readable terminal report.
func WriteText(w io.Writer, res *rules.CheckResult, opts Options) error {
	paint := func(code, s string) string {
		if !opts.Color {
			return s
		}
		return code + s + ansiReset
	}

	for _, f := range res.Findings {
		badge := paint(ansiBold+ansiRed, "FAIL")
		if f.Severity == config.SeverityWarn {
			badge = paint(ansiBold+ansiYellow, "WARN")
		}
		loc := f.File
		if f.Line > 0 {
			loc = fmt.Sprintf("%s:%d", f.File, f.Line)
		}
		ruleTag := paint(ansiCyan, "["+f.RuleID+"]")

		if _, err := fmt.Fprintf(w, "%s  %s  %s  %s\n", badge, paint(ansiBold, loc), ruleTag, f.Message); err != nil {
			return err
		}
		if f.Before != "" {
			if _, err := fmt.Fprintf(w, "      %s %s\n", paint(ansiRed, "-"), paint(ansiDim, f.Before)); err != nil {
				return err
			}
		}
		if f.After != "" {
			if _, err := fmt.Fprintf(w, "      %s %s\n", paint(ansiGreen, "+"), paint(ansiDim, f.After)); err != nil {
				return err
			}
		}
	}

	if len(opts.Mutations) > 0 {
		if len(res.Findings) > 0 {
			_, _ = fmt.Fprintln(w)
		}
		for _, m := range opts.Mutations {
			var badge string
			switch m.Status {
			case mutate.StatusPassed:
				badge = paint(ansiBold+ansiGreen, "MUT-PASS")
			case mutate.StatusFailed:
				badge = paint(ansiBold+ansiRed, "MUT-FAIL")
			default:
				badge = paint(ansiYellow, "MUT-SKIP")
			}
			line := fmt.Sprintf("%s  %s (%s) — %s", badge, m.Tool, m.Language, m.Summary)
			if m.DurationMs > 0 {
				line += fmt.Sprintf(" (%dms)", m.DurationMs)
			}
			if m.Status == mutate.StatusNotInstalled && m.InstallHint != "" {
				line += paint(ansiDim, fmt.Sprintf(" [install: %s]", m.InstallHint))
			}
			if _, err := fmt.Fprintln(w, line); err != nil {
				return err
			}
		}
	}

	if len(res.Findings) > 0 || len(opts.Mutations) > 0 {
		_, _ = fmt.Fprintln(w)
	}

	statusBadge := paint(ansiBold+ansiGreen, "PASS")
	if !res.Passed || anyMutationFailed(opts.Mutations) {
		statusBadge = paint(ansiBold+ansiRed, "FAIL")
	}

	summary := fmt.Sprintf(
		"%s  testguard: %d %s, %d %s across %d %s (%dms)",
		statusBadge,
		res.Summary.Errors, pluralize("error", res.Summary.Errors),
		res.Summary.Warnings, pluralize("warning", res.Summary.Warnings),
		res.Summary.FilesChecked, pluralize("file", res.Summary.FilesChecked),
		res.DurationMs,
	)
	if res.Summary.AllowedOverrides > 0 {
		summary += fmt.Sprintf(" [%d allowed via testguard:allow]", res.Summary.AllowedOverrides)
	}
	_, err := fmt.Fprintln(w, summary)
	return err
}

// FormatHookStderr produces crisp, actionable feedback for coding agents (Claude Code / Codex) and pre-commit.
func FormatHookStderr(res *rules.CheckResult) string {
	var sb strings.Builder
	sb.WriteString("testguard blocked this action — test/build integrity violation detected:\n\n")
	for _, f := range res.Findings {
		if f.Severity != config.SeverityError {
			continue
		}
		loc := f.File
		if f.Line > 0 {
			loc = fmt.Sprintf("%s:%d", f.File, f.Line)
		}
		fmt.Fprintf(&sb, "  FAIL  %s  [%s]  %s\n", loc, f.RuleID, f.Message)
		if f.Before != "" {
			fmt.Fprintf(&sb, "        - %s\n", f.Before)
		}
		if f.After != "" {
			fmt.Fprintf(&sb, "        + %s\n", f.After)
		}
	}
	sb.WriteString("\nFix the underlying implementation instead of deleting/skipping tests, weakening assertions, or smuggling suppressions.\n")
	sb.WriteString("If a test change is intentional, add an inline `// testguard:allow <reason>` (or `# testguard:allow <reason>`) comment or `Testguard-Allow: <reason>` commit trailer.\n")
	return sb.String()
}

func anyMutationFailed(muts []mutate.Result) bool {
	for _, m := range muts {
		if m.Status == mutate.StatusFailed {
			return true
		}
	}
	return false
}

func pluralize(word string, n int) string {
	if n == 1 {
		return word
	}
	return word + "s"
}
