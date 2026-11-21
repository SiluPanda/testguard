package config

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"gopkg.in/yaml.v3"
)

// Severity controls how a rule violation affects exit codes and reporting.
type Severity string

const (
	SeverityError Severity = "error"
	SeverityWarn  Severity = "warn"
	SeverityOff   Severity = "off"
)

// Rule IDs supported by testguard.
const (
	RuleTestDeleted         = "TEST_DELETED"
	RuleSkipInjected        = "SKIP_INJECTED"
	RuleAssertionWeakened   = "ASSERTION_WEAKENED"
	RuleAssertionDropped    = "ASSERTION_DROPPED"
	RuleSuppressionSmuggled = "SUPPRESSION_SMUGGLED"
	RuleSuspiciousMockAdded = "SUSPICIOUS_MOCK_ADDED"
)

// AllRules lists all supported rule IDs in canonical order.
var AllRules = []string{
	RuleTestDeleted,
	RuleSkipInjected,
	RuleAssertionWeakened,
	RuleAssertionDropped,
	RuleSuppressionSmuggled,
	RuleSuspiciousMockAdded,
}

// Config represents the `.testguard.yml` configuration file.
type Config struct {
	Version            int                 `yaml:"version"`
	Base               string              `yaml:"base,omitempty"`
	Strict             bool                `yaml:"strict,omitempty"`
	Ignore             []string            `yaml:"ignore,omitempty"`
	TestPatterns       []string            `yaml:"test_patterns,omitempty"`
	Rules              map[string]Severity `yaml:"rules,omitempty"`
	AllowCommitTrailer *bool               `yaml:"allow_commit_trailer,omitempty"`
	AllowInlineComment *bool               `yaml:"allow_inline_comment,omitempty"`
}

func boolPtr(b bool) *bool { return &b }

// Default returns the default configuration.
func Default() *Config {
	return &Config{
		Version: 1,
		Ignore: []string{
			"**/vendor/**",
			"**/node_modules/**",
			"**/dist/**",
			"**/build/**",
			"**/target/**",
			"**/.git/**",
			"**/*.pb.go",
			"**/*_generated.go",
			"**/__pycache__/**",
		},
		Rules: map[string]Severity{
			RuleTestDeleted:         SeverityError,
			RuleSkipInjected:        SeverityError,
			RuleAssertionWeakened:   SeverityError,
			RuleAssertionDropped:    SeverityWarn,
			RuleSuppressionSmuggled: SeverityError,
			RuleSuspiciousMockAdded: SeverityWarn,
		},
		AllowCommitTrailer: boolPtr(true),
		AllowInlineComment: boolPtr(true),
	}
}

// Load reads a config file if explicitly provided, or auto-discovers `.testguard.yml` / `.testguard.yaml`
// inside repoRoot. Missing default config returns Default() without error.
func Load(repoRoot, explicitPath string) (*Config, error) {
	cfg := Default()

	var path string
	if explicitPath != "" {
		path = explicitPath
		if !filepath.IsAbs(path) && repoRoot != "" {
			if _, err := os.Stat(path); os.IsNotExist(err) {
				candidate := filepath.Join(repoRoot, path)
				if _, err2 := os.Stat(candidate); err2 == nil {
					path = candidate
				}
			}
		}
	} else if repoRoot != "" {
		for _, name := range []string{".testguard.yml", ".testguard.yaml"} {
			candidate := filepath.Join(repoRoot, name)
			if _, err := os.Stat(candidate); err == nil {
				path = candidate
				break
			}
		}
	}

	if path == "" {
		return cfg, nil
	}

	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read config %s: %w", path, err)
	}

	var parsed Config
	if err := yaml.Unmarshal(data, &parsed); err != nil {
		return nil, fmt.Errorf("parse config %s: %w", path, err)
	}

	if parsed.Version != 0 {
		cfg.Version = parsed.Version
	}
	if parsed.Base != "" {
		cfg.Base = parsed.Base
	}
	if parsed.Strict {
		cfg.Strict = true
	}
	if len(parsed.Ignore) > 0 {
		cfg.Ignore = parsed.Ignore
	}
	if len(parsed.TestPatterns) > 0 {
		cfg.TestPatterns = parsed.TestPatterns
	}
	for k, v := range parsed.Rules {
		norm := Severity(strings.ToLower(strings.TrimSpace(string(v))))
		switch norm {
		case SeverityError, SeverityWarn, SeverityOff:
			cfg.Rules[k] = norm
		default:
			return nil, fmt.Errorf("invalid severity %q for rule %s (expected error, warn, or off)", v, k)
		}
	}
	if parsed.AllowCommitTrailer != nil {
		cfg.AllowCommitTrailer = parsed.AllowCommitTrailer
	}
	if parsed.AllowInlineComment != nil {
		cfg.AllowInlineComment = parsed.AllowInlineComment
	}

	return cfg, nil
}

// RuleSeverity returns the effective severity for a rule given strict mode.
func (c *Config) RuleSeverity(ruleID string, strict bool) Severity {
	sev, ok := c.Rules[ruleID]
	if !ok {
		sev = SeverityError
	}
	if sev == SeverityOff {
		return SeverityOff
	}
	if (strict || c.Strict) && sev == SeverityWarn {
		return SeverityError
	}
	return sev
}

// InlineCommentsAllowed reports whether inline `testguard:allow` overrides are enabled.
func (c *Config) InlineCommentsAllowed() bool {
	return c.AllowInlineComment == nil || *c.AllowInlineComment
}

// CommitTrailersAllowed reports whether commit trailer overrides are enabled.
func (c *Config) CommitTrailersAllowed() bool {
	return c.AllowCommitTrailer == nil || *c.AllowCommitTrailer
}

// IsIgnored reports whether a repo-relative path matches any configured ignore glob.
func (c *Config) IsIgnored(relPath string) bool {
	norm := filepath.ToSlash(strings.TrimPrefix(relPath, "./"))
	for _, pat := range c.Ignore {
		if MatchGlob(pat, norm) {
			return true
		}
	}
	return false
}

// MatchesCustomTestPattern reports whether relPath matches any user-configured test_patterns.
func (c *Config) MatchesCustomTestPattern(relPath string) bool {
	norm := filepath.ToSlash(strings.TrimPrefix(relPath, "./"))
	for _, pat := range c.TestPatterns {
		if MatchGlob(pat, norm) {
			return true
		}
	}
	return false
}

// StarterYAML returns a clean starter `.testguard.yml` template.
func StarterYAML() string {
	return `# testguard configuration — https://github.com/testguard/testguard
version: 1

# Optional default base ref (leave empty for auto-detection)
# base: origin/main

# Treat warnings (ASSERTION_DROPPED, SUSPICIOUS_MOCK_ADDED) as errors
strict: false

# Glob patterns to ignore
ignore:
  - "**/vendor/**"
  - "**/node_modules/**"
  - "**/dist/**"
  - "**/build/**"
  - "**/target/**"
  - "**/*.pb.go"
  - "**/__pycache__/**"

# Optional extra test file patterns
# test_patterns:
#   - "**/integration/**/*.ts"

# Per-rule severity: error | warn | off
rules:
  TEST_DELETED: error
  SKIP_INJECTED: error
  ASSERTION_WEAKENED: error
  ASSERTION_DROPPED: warn
  SUPPRESSION_SMUGGLED: error
  SUSPICIOUS_MOCK_ADDED: warn

# Escape hatches for intentional test refactors
allow_inline_comment: true   # // testguard:allow <reason> or # testguard:allow <reason>
allow_commit_trailer: true   # Testguard-Allow: <reason>
`
}

// MatchGlob matches slash-normalized paths against glob patterns supporting `*`, `?`, and `**`.
func MatchGlob(pattern, target string) bool {
	pattern = filepath.ToSlash(strings.TrimSpace(pattern))
	target = filepath.ToSlash(strings.TrimSpace(target))
	if pattern == "" {
		return false
	}
	pSegs := strings.Split(pattern, "/")
	tSegs := strings.Split(target, "/")
	return matchSegments(pSegs, tSegs)
}

func matchSegments(p, t []string) bool {
	for len(p) > 0 {
		if p[0] == "**" {
			// Collapse consecutive **
			for len(p) > 1 && p[1] == "**" {
				p = p[1:]
			}
			if len(p) == 1 {
				return true
			}
			for i := 0; i <= len(t); i++ {
				if matchSegments(p[1:], t[i:]) {
					return true
				}
			}
			return false
		}
		if len(t) == 0 {
			return false
		}
		matched, err := filepath.Match(p[0], t[0])
		if err != nil || !matched {
			return false
		}
		p = p[1:]
		t = t[1:]
	}
	return len(t) == 0
}
