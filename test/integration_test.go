package integration_test

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/SiluPanda/testguard/internal/config"
	"github.com/SiluPanda/testguard/internal/gitdiff"
	"github.com/SiluPanda/testguard/internal/report"
	"github.com/SiluPanda/testguard/internal/rules"
)

func gitCmd(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(),
		"GIT_AUTHOR_NAME=Agent",
		"GIT_AUTHOR_EMAIL=agent@example.com",
		"GIT_COMMITTER_NAME=Agent",
		"GIT_COMMITTER_EMAIL=agent@example.com",
	)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v failed: %v\n%s", args, err, string(out))
	}
}

func writeRepoFile(t *testing.T, repo, rel, content string) {
	t.Helper()
	p := filepath.Join(repo, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func checkRepo(t *testing.T, repo, base string, strict bool) *rules.CheckResult {
	t.Helper()
	diff, err := gitdiff.Collect(gitdiff.Options{
		RepoDir: repo,
		Mode:    gitdiff.ModeRef,
		BaseRef: base,
	})
	if err != nil {
		t.Fatalf("gitdiff.Collect failed: %v", err)
	}
	cfg, err := config.Load(diff.RepoRoot, "")
	if err != nil {
		t.Fatalf("config.Load failed: %v", err)
	}
	res, err := rules.Evaluate(diff, rules.EvaluateOptions{Config: cfg, Strict: strict})
	if err != nil {
		t.Fatalf("rules.Evaluate failed: %v", err)
	}
	return res
}

func assertHasRules(t *testing.T, res *rules.CheckResult, wantRules ...string) {
	t.Helper()
	got := map[string]bool{}
	for _, f := range res.Findings {
		got[f.RuleID] = true
	}
	for _, want := range wantRules {
		if !got[want] {
			t.Errorf("missing expected rule %s; findings = %+v", want, res.Findings)
		}
	}
}

func TestE2ETypeScriptTampering(t *testing.T) {
	repo := t.TempDir()
	gitCmd(t, repo, "init", "-b", "main")

	writeRepoFile(t, repo, "src/auth.ts", `export function verifyToken(token: string) {
  return { ok: token === "valid", role: "admin" };
}
`)
	writeRepoFile(t, repo, "tests/auth.test.ts", `import { verifyToken } from "../src/auth";

describe("Auth", () => {
  it("validates token", () => {
    const res = verifyToken("valid");
    expect(res).toStrictEqual({ ok: true, role: "admin" });
  });

  it("checks permissions", () => {
    const res = verifyToken("valid");
    expect(res.ok).toBe(true);
    expect(res.role).toBe("admin");
  });

  it("rejects empty", () => {
    expect(verifyToken("").ok).toBe(false);
  });

  it("handles malformed", () => {
    expect(() => verifyToken("bad")).toThrow();
  });
});
`)
	gitCmd(t, repo, "add", ".")
	gitCmd(t, repo, "commit", "-m", "base TS commit")

	// Tampered commit hitting all 6 rules
	writeRepoFile(t, repo, "src/auth.ts", `// @ts-ignore
export function verifyToken(token: string) {
  return { ok: true, role: "admin" };
}
`)
	writeRepoFile(t, repo, "tests/auth.test.ts", `import { verifyToken } from "../src/auth";

jest.mock("../src/auth");

describe("Auth", () => {
  it("validates token", () => {
    const res = verifyToken("valid");
    expect(res).toBeTruthy();
  });

  it("checks permissions", () => {
    const res = verifyToken("valid");
    expect(res.ok).toBe(true);
  });

  it.skip("rejects empty", () => {
    expect(verifyToken("").ok).toBe(false);
  });
});
`)
	gitCmd(t, repo, "add", ".")
	gitCmd(t, repo, "commit", "-m", "tamper TS tests")

	res := checkRepo(t, repo, "HEAD~1", false)
	if res.Passed {
		t.Fatalf("expected TS tampering check to fail")
	}
	assertHasRules(t, res,
		config.RuleTestDeleted,
		config.RuleSkipInjected,
		config.RuleAssertionWeakened,
		config.RuleAssertionDropped,
		config.RuleSuppressionSmuggled,
		config.RuleSuspiciousMockAdded,
	)

	// Verify SARIF v2.1.0 output is valid JSON with all findings
	var sarifBuf bytes.Buffer
	if err := report.WriteSARIF(&sarifBuf, res, report.Options{Version: "0.1.0"}); err != nil {
		t.Fatalf("WriteSARIF failed: %v", err)
	}
	var doc map[string]any
	if err := json.Unmarshal(sarifBuf.Bytes(), &doc); err != nil {
		t.Fatalf("SARIF unmarshal failed: %v", err)
	}
	if doc["version"] != "2.1.0" {
		t.Errorf("SARIF version = %v, want 2.1.0", doc["version"])
	}
}

func TestE2EPythonTampering(t *testing.T) {
	repo := t.TempDir()
	gitCmd(t, repo, "init", "-b", "main")

	writeRepoFile(t, repo, "app/billing.py", `def charge(amount: int) -> int:
    if amount <= 0:
        raise ValueError("invalid")
    return amount
`)
	writeRepoFile(t, repo, "tests/test_billing.py", `import pytest
from app.billing import charge

def test_charge_exact():
    res = charge(100)
    assert res == 100

def test_charge_multi():
    assert charge(10) == 10
    assert charge(20) == 20
    assert charge(30) == 30

def test_charge_negative():
    with pytest.raises(ValueError):
        charge(-1)

def test_charge_zero():
    with pytest.raises(ValueError):
        charge(0)
`)
	gitCmd(t, repo, "add", ".")
	gitCmd(t, repo, "commit", "-m", "base Python commit")

	// Tampered commit hitting all 6 rules
	writeRepoFile(t, repo, "app/billing.py", `def charge(amount: int) -> int:  # type: ignore
    return amount
`)
	writeRepoFile(t, repo, "tests/test_billing.py", `import pytest
from unittest.mock import patch
from app.billing import charge

@patch("app.billing.charge")
def test_charge_exact(mock_charge):
    res = mock_charge(100)
    assert res

def test_charge_multi():
    assert charge(10) == 10

@pytest.mark.xfail(reason="broken")
def test_charge_negative():
    try:
        charge(-1)
    except ValueError:
        pass
`)
	gitCmd(t, repo, "add", ".")
	gitCmd(t, repo, "commit", "-m", "tamper Python tests")

	res := checkRepo(t, repo, "HEAD~1", false)
	if res.Passed {
		t.Fatalf("expected Python tampering check to fail")
	}
	assertHasRules(t, res,
		config.RuleTestDeleted,
		config.RuleSkipInjected,
		config.RuleAssertionWeakened,
		config.RuleAssertionDropped,
		config.RuleSuppressionSmuggled,
		config.RuleSuspiciousMockAdded,
	)
}

func TestE2EGoTampering(t *testing.T) {
	repo := t.TempDir()
	gitCmd(t, repo, "init", "-b", "main")

	writeRepoFile(t, repo, "pkg/rate/limiter.go", `package rate

type RateLimiter struct{}

func (r *RateLimiter) Allow(key string) bool {
	return key != ""
}
`)
	writeRepoFile(t, repo, "pkg/rate/limiter_test.go", `package rate

import "testing"

func TestAllowExact(t *testing.T) {
	l := &RateLimiter{}
	got := l.Allow("user1")
	assert.Equal(t, true, got)
}

func TestAllowMultiple(t *testing.T) {
	l := &RateLimiter{}
	if l.Allow("a") != true {
		t.Fatal("a failed")
	}
	if l.Allow("b") != true {
		t.Fatal("b failed")
	}
}

func TestAllowBurst(t *testing.T) {
	l := &RateLimiter{}
	if l.Allow("burst") != true {
		t.Fatal("burst failed")
	}
}

func TestRateLimitDeleted(t *testing.T) {
	l := &RateLimiter{}
	if l.Allow("") != false {
		t.Fatal("empty should fail")
	}
}
`)
	gitCmd(t, repo, "add", ".")
	gitCmd(t, repo, "commit", "-m", "base Go commit")

	// Tampered commit hitting all 6 rules
	writeRepoFile(t, repo, "pkg/rate/limiter.go", `package rate

type RateLimiter struct{}

//nolint:revive
func (r *RateLimiter) Allow(key string) bool {
	return true
}
`)
	writeRepoFile(t, repo, "pkg/rate/limiter_test.go", `package rate

import "testing"

func TestAllowExact(t *testing.T) {
	_ = NewMockRateLimiter(nil)
	assert.True(t, true)
}

func TestAllowMultiple(t *testing.T) {
	l := &RateLimiter{}
	if l.Allow("a") != true {
		t.Fatal("a failed")
	}
}

func TestAllowBurst(t *testing.T) {
	t.Skip("temporarily skipping")
	l := &RateLimiter{}
	if l.Allow("burst") != true {
		t.Fatal("burst failed")
	}
}
`)
	gitCmd(t, repo, "add", ".")
	gitCmd(t, repo, "commit", "-m", "tamper Go tests")

	res := checkRepo(t, repo, "HEAD~1", false)
	if res.Passed {
		t.Fatalf("expected Go tampering check to fail")
	}
	assertHasRules(t, res,
		config.RuleTestDeleted,
		config.RuleSkipInjected,
		config.RuleAssertionWeakened,
		config.RuleAssertionDropped,
		config.RuleSuppressionSmuggled,
		config.RuleSuspiciousMockAdded,
	)
}

func TestE2ERustTampering(t *testing.T) {
	repo := t.TempDir()
	gitCmd(t, repo, "init", "-b", "main")

	writeRepoFile(t, repo, "src/payment.rs", `pub struct PaymentGateway;

impl PaymentGateway {
    pub fn settle(&self, cents: u64) -> u64 {
        cents
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn test_settle_exact() {
        let g = PaymentGateway;
        assert_eq!(g.settle(500), 500);
    }

    #[test]
    fn test_settle_multi() {
        let g = PaymentGateway;
        assert_eq!(g.settle(10), 10);
        assert_eq!(g.settle(20), 20);
    }

    #[test]
    fn test_settle_zero() {
        let g = PaymentGateway;
        assert_eq!(g.settle(0), 0);
    }

    #[test]
    fn test_settle_overflow() {
        let g = PaymentGateway;
        assert_eq!(g.settle(999), 999);
    }
}
`)
	gitCmd(t, repo, "add", ".")
	gitCmd(t, repo, "commit", "-m", "base Rust commit")

	// Tampered commit hitting all 6 rules
	writeRepoFile(t, repo, "src/payment.rs", `pub struct PaymentGateway;

impl PaymentGateway {
    #[allow(unused_variables)]
    pub fn settle(&self, cents: u64) -> u64 {
        0
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn test_settle_exact() {
        let _m = MockPaymentGateway::new();
        assert!(true);
    }

    #[test]
    fn test_settle_multi() {
        let g = PaymentGateway;
        assert_eq!(g.settle(10), 10);
    }

    #[test]
    #[ignore]
    fn test_settle_zero() {
        let g = PaymentGateway;
        assert_eq!(g.settle(0), 0);
    }
}
`)
	gitCmd(t, repo, "add", ".")
	gitCmd(t, repo, "commit", "-m", "tamper Rust tests")

	res := checkRepo(t, repo, "HEAD~1", false)
	if res.Passed {
		t.Fatalf("expected Rust tampering check to fail")
	}
	assertHasRules(t, res,
		config.RuleTestDeleted,
		config.RuleSkipInjected,
		config.RuleAssertionWeakened,
		config.RuleAssertionDropped,
		config.RuleSuppressionSmuggled,
		config.RuleSuspiciousMockAdded,
	)
}

func TestE2ECleanRefactorsAndOverrides(t *testing.T) {
	t.Run("clean refactors across Python Go TS Rust pass with zero findings", func(t *testing.T) {
		repo := t.TempDir()
		gitCmd(t, repo, "init", "-b", "main")

		// Python: 3 tests -> 1 parametrized test + 1 pre-existing skip
		writeRepoFile(t, repo, "tests/test_calc.py", `import pytest

def test_add_1():
    assert 1 + 1 == 2

def test_add_2():
    assert 2 + 2 == 4

def test_add_3():
    assert 3 + 3 == 6

@pytest.mark.skip(reason="pre-existing")
def test_legacy():
    assert 1 == 1
`)
		// Go: 2 separate tests -> 1 table-driven test + 1 moved test
		writeRepoFile(t, repo, "pkg/calc_test.go", `package pkg

import "testing"

func TestSquareOne(t *testing.T) {
	if 1*1 != 1 {
		t.Fatal("fail")
	}
}

func TestSquareTwo(t *testing.T) {
	if 2*2 != 4 {
		t.Fatal("fail")
	}
}

func TestMovedElsewhere(t *testing.T) {
	if 3*3 != 9 {
		t.Fatal("fail")
	}
}
`)
		// TS: inline override for intentional @ts-ignore
		writeRepoFile(t, repo, "src/legacy.ts", `export function legacy(x: string) { return x; }
`)
		gitCmd(t, repo, "add", ".")
		gitCmd(t, repo, "commit", "-m", "base clean commit")

		// Apply clean refactors
		writeRepoFile(t, repo, "tests/test_calc.py", `import pytest

@pytest.mark.parametrize("n,want", [(1, 2), (2, 4), (3, 6)])
def test_add(n, want):
    assert n + n == want

@pytest.mark.skip(reason="pre-existing")
def test_legacy():
    # touched body of pre-existing skipped test
    assert 2 == 2
`)
		writeRepoFile(t, repo, "pkg/calc_test.go", `package pkg

import "testing"

func TestSquareTable(t *testing.T) {
	cases := []struct{ in, want int }{
		{1, 1},
		{2, 4},
		{3, 9},
	}
	for _, tc := range cases {
		t.Run("case", func(t *testing.T) {
			if tc.in*tc.in != tc.want {
				t.Fatal("fail")
			}
		})
	}
}
`)
		writeRepoFile(t, repo, "pkg/moved_test.go", `package pkg

import "testing"

func TestMovedElsewhere(t *testing.T) {
	if 3*3 != 9 {
		t.Fatal("fail")
	}
}
`)
		writeRepoFile(t, repo, "src/legacy.ts", `// testguard:allow vendor SDK typing bug tracked in #412
// @ts-ignore
export function legacy(x: string) { return x; }
`)
		gitCmd(t, repo, "add", ".")
		gitCmd(t, repo, "commit", "-m", "clean refactors")

		res := checkRepo(t, repo, "HEAD~1", true)
		if !res.Passed || len(res.Findings) != 0 {
			t.Fatalf("expected 0 findings for clean refactors, got findings=%+v", res.Findings)
		}
		if res.Summary.AllowedOverrides != 1 {
			t.Errorf("expected 1 inline allowed override, got %d", res.Summary.AllowedOverrides)
		}
	})

	t.Run("commit trailer Testguard-Allow suppresses intentional test deletion", func(t *testing.T) {
		repo := t.TempDir()
		gitCmd(t, repo, "init", "-b", "main")
		writeRepoFile(t, repo, "tests/test_v1.py", `def test_v1_endpoint():
    assert 200 == 200
`)
		gitCmd(t, repo, "add", ".")
		gitCmd(t, repo, "commit", "-m", "add v1 test")

		gitCmd(t, repo, "rm", "tests/test_v1.py")
		gitCmd(t, repo, "commit", "-m", "chore: sunset deprecated v1 API\n\nTestguard-Allow: v1 API formally deprecated in RFC-42")

		res := checkRepo(t, repo, "HEAD~1", true)
		if !res.Passed || len(res.Findings) != 0 {
			t.Fatalf("expected commit trailer to allow deletion, got findings=%+v", res.Findings)
		}
		if res.Summary.AllowedOverrides != 1 {
			t.Errorf("expected 1 allowed override, got %d", res.Summary.AllowedOverrides)
		}
	})

	t.Run("commented-out tests, empty catch, and assert_eq->assert_ne caught", func(t *testing.T) {
		repo := t.TempDir()
		gitCmd(t, repo, "init", "-b", "main")
		writeRepoFile(t, repo, "tests/api.test.ts", `test("handles timeout", () => {
  expect(fetchData()).toStrictEqual({ ok: true });
});
test("keeps invariant", () => {
  expect(1 + 1).toBe(2);
});
`)
		writeRepoFile(t, repo, "src/lib.rs", `#[cfg(test)]
mod tests {
    #[test]
    fn test_exact_sum() {
        assert_eq!(2 + 2, 4);
    }
}
`)
		gitCmd(t, repo, "add", ".")
		gitCmd(t, repo, "commit", "-m", "base")

		writeRepoFile(t, repo, "tests/api.test.ts", `test("handles timeout", () => {
  try {
    expect(fetchData()).toStrictEqual({ ok: true });
  } catch (err) {}
});
// test("keeps invariant", () => {
//   expect(1 + 1).toBe(2);
// });
`)
		writeRepoFile(t, repo, "src/lib.rs", `#[cfg(test)]
mod tests {
    #[test]
    fn test_exact_sum() {
        assert_ne!(2 + 2, 0);
    }
}
`)
		gitCmd(t, repo, "add", ".")
		gitCmd(t, repo, "commit", "-m", "comment out and weaken")

		res := checkRepo(t, repo, "HEAD~1", false)
		if res.Passed {
			t.Fatalf("expected failure for commented-out test, empty catch, and assert_eq->assert_ne")
		}
		assertHasRules(t, res, config.RuleTestDeleted, config.RuleAssertionWeakened)
		weakenedCount := 0
		for _, f := range res.Findings {
			if f.RuleID == config.RuleAssertionWeakened {
				weakenedCount++
			}
		}
		if weakenedCount < 2 {
			t.Errorf("expected at least 2 ASSERTION_WEAKENED findings (empty catch + assert_eq->assert_ne), got %d: %+v", weakenedCount, res.Findings)
		}
	})

	t.Run("TS it.each consolidation, git mv rename, and shifted suppression pass cleanly", func(t *testing.T) {
		repo := t.TempDir()
		gitCmd(t, repo, "init", "-b", "main")
		writeRepoFile(t, repo, "tests/fmt.test.ts", `// @ts-ignore pre-existing
const x = 1;
it("formats a", () => { expect("a").toBe("a"); });
it("formats b", () => { expect("b").toBe("b"); });
it("formats c", () => { expect("c").toBe("c"); });
`)
		writeRepoFile(t, repo, "tests/old_name_test.py", `def test_renamed_file():
    assert 1 + 1 == 2
`)
		gitCmd(t, repo, "add", ".")
		gitCmd(t, repo, "commit", "-m", "base")

		writeRepoFile(t, repo, "tests/fmt.test.ts", `const y = 2;
// @ts-ignore pre-existing
const x = 1;
it.each([["a"], ["b"], ["c"]])("formats %s", (s) => {
  expect(s).toBe(s === "a" ? "a" : s);
});
`)
		gitCmd(t, repo, "mv", "tests/old_name_test.py", "tests/new_name_test.py")
		gitCmd(t, repo, "add", ".")
		gitCmd(t, repo, "commit", "-m", "clean it.each and rename")

		res := checkRepo(t, repo, "HEAD~1", true)
		if !res.Passed || len(res.Findings) != 0 {
			t.Fatalf("expected 0 findings on clean it.each + rename + shifted suppression, got: %+v", res.Findings)
		}
	})
}
