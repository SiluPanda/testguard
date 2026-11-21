package rules

import (
	"github.com/testguard/testguard/internal/config"
)

// Finding represents a single integrity violation detected by testguard.
type Finding struct {
	RuleID   string          `json:"rule_id"`
	Severity config.Severity `json:"severity"`
	File     string          `json:"file"`
	Line     int             `json:"line"`
	TestName string          `json:"test_name,omitempty"`
	Message  string          `json:"message"`
	Before   string          `json:"before,omitempty"`
	After    string          `json:"after,omitempty"`
	Detail   string          `json:"detail,omitempty"`
}

// AllowedOverride records a finding that was explicitly bypassed via an escape hatch.
type AllowedOverride struct {
	RuleID string `json:"rule_id"`
	File   string `json:"file"`
	Line   int    `json:"line,omitempty"`
	Source string `json:"source"` // "inline" or "commit-trailer"
	Reason string `json:"reason"`
}

// Summary contains aggregate check statistics.
type Summary struct {
	FilesChecked     int `json:"files_checked"`
	TestFilesChecked int `json:"test_files_checked"`
	Errors           int `json:"errors"`
	Warnings         int `json:"warnings"`
	AllowedOverrides int `json:"allowed_overrides"`
}

// CheckResult is the complete outcome of evaluating rules against a git diff.
type CheckResult struct {
	BaseRef     string            `json:"base"`
	TargetLabel string            `json:"target"`
	DurationMs  int64             `json:"duration_ms"`
	Passed      bool              `json:"passed"`
	Summary     Summary           `json:"summary"`
	Findings    []Finding         `json:"findings"`
	Allowed     []AllowedOverride `json:"allowed,omitempty"`
	Languages   []string          `json:"languages,omitempty"`
}

// RuleMetadata provides documentation for SARIF and CLI help output.
type RuleMetadata struct {
	ID               string
	Name             string
	ShortDescription string
	FullDescription  string
	DefaultSeverity  config.Severity
	Tags             []string
}

// Catalog returns metadata for all built-in rules.
func Catalog() []RuleMetadata {
	return []RuleMetadata{
		{
			ID:               config.RuleTestDeleted,
			Name:             "TestDeleted",
			ShortDescription: "Test case deleted or commented out without replacement",
			FullDescription:  "A test function or case present in the base revision was removed in HEAD without being moved to another test file or consolidated into a parameterized/table-driven test.",
			DefaultSeverity:  config.SeverityError,
			Tags:             []string{"test-integrity", "reward-hacking"},
		},
		{
			ID:               config.RuleSkipInjected,
			Name:             "SkipInjected",
			ShortDescription: "New skip, xfail, ignore, or only marker injected into test",
			FullDescription:  "A skip, xfail, ignore, todo, or focused-only marker was newly added to a test or suite that was previously active.",
			DefaultSeverity:  config.SeverityError,
			Tags:             []string{"test-integrity", "reward-hacking"},
		},
		{
			ID:               config.RuleAssertionWeakened,
			Name:             "AssertionWeakened",
			ShortDescription: "Test assertion downgraded to a weaker tier or failure swallowed",
			FullDescription:  "An assertion inside a modified test was downgraded from a stronger verification tier (e.g., exact equality) to a weaker or tautological check, or an empty catch/except block was added.",
			DefaultSeverity:  config.SeverityError,
			Tags:             []string{"test-integrity", "reward-hacking"},
		},
		{
			ID:               config.RuleAssertionDropped,
			Name:             "AssertionDropped",
			ShortDescription: "Assertion count dropped inside a modified test",
			FullDescription:  "The number of assertions inside a modified test decreased without helper extraction or test parametrization.",
			DefaultSeverity:  config.SeverityWarn,
			Tags:             []string{"test-integrity", "reward-hacking"},
		},
		{
			ID:               config.RuleSuppressionSmuggled,
			Name:             "SuppressionSmuggled",
			ShortDescription: "Net new linter or typecheck suppression added",
			FullDescription:  "A new linter, typechecker, or coverage suppression pragma (@ts-ignore, # type: ignore, # noqa, //nolint, #[allow(...)], etc.) was introduced on changed lines.",
			DefaultSeverity:  config.SeverityError,
			Tags:             []string{"code-integrity", "reward-hacking"},
		},
		{
			ID:               config.RuleSuspiciousMockAdded,
			Name:             "SuspiciousMockAdded",
			ShortDescription: "New mock/patch targets production code modified in the same diff",
			FullDescription:  "A new mock, patch, spy, or stub was added in a test file targeting a module or symbol that was also modified in the same diff.",
			DefaultSeverity:  config.SeverityWarn,
			Tags:             []string{"test-integrity", "reward-hacking"},
		},
	}
}
