package config

import (
	"os"
	"path/filepath"
	"testing"
)

func TestMatchGlob(t *testing.T) {
	cases := []struct {
		pattern string
		target  string
		want    bool
	}{
		{"**/vendor/**", "vendor/pkg/a.go", true},
		{"**/vendor/**", "a/b/vendor/c/d.go", true},
		{"**/*.pb.go", "api/v1/user.pb.go", true},
		{"**/*.pb.go", "user.pb.go", true},
		{"**/*.pb.go", "api/v1/user.go", false},
		{"tests/*.py", "tests/test_a.py", true},
		{"tests/*.py", "tests/sub/test_a.py", false},
		{"**/integration/**/*.ts", "apps/web/integration/auth/login.ts", true},
	}
	for _, tc := range cases {
		got := MatchGlob(tc.pattern, tc.target)
		if got != tc.want {
			t.Errorf("MatchGlob(%q, %q) = %v, want %v", tc.pattern, tc.target, got, tc.want)
		}
	}
}

func TestLoadAndStrictSeverity(t *testing.T) {
	dir := t.TempDir()
	yml := `
version: 1
base: origin/main
rules:
  ASSERTION_DROPPED: warn
  SUSPICIOUS_MOCK_ADDED: off
ignore:
  - "**/generated/**"
`
	if err := os.WriteFile(filepath.Join(dir, ".testguard.yml"), []byte(yml), 0o644); err != nil {
		t.Fatal(err)
	}

	cfg, err := Load(dir, "")
	if err != nil {
		t.Fatalf("Load failed: %v", err)
	}
	if cfg.Base != "origin/main" {
		t.Errorf("Base = %q, want origin/main", cfg.Base)
	}
	if cfg.RuleSeverity(RuleAssertionDropped, false) != SeverityWarn {
		t.Errorf("non-strict ASSERTION_DROPPED should be warn")
	}
	if cfg.RuleSeverity(RuleAssertionDropped, true) != SeverityError {
		t.Errorf("strict ASSERTION_DROPPED should be error")
	}
	if cfg.RuleSeverity(RuleSuspiciousMockAdded, true) != SeverityOff {
		t.Errorf("off rule should stay off even in strict mode")
	}
	if !cfg.IsIgnored("pkg/generated/foo.go") {
		t.Errorf("expected generated path to be ignored")
	}
}
