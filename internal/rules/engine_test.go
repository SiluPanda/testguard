package rules

import (
	"testing"

	"github.com/SiluPanda/testguard/internal/config"
	"github.com/SiluPanda/testguard/internal/gitdiff"
)

func hasRule(res *CheckResult, ruleID string) bool {
	for _, f := range res.Findings {
		if f.RuleID == ruleID {
			return true
		}
	}
	return false
}

func TestRulesPositiveAllSix(t *testing.T) {
	diff := &gitdiff.DiffResult{
		BaseRef:     "main",
		TargetLabel: "HEAD",
		Files: []gitdiff.FileDiff{
			{
				Status:  gitdiff.StatusModified,
				OldPath: "src/billing.ts",
				NewPath: "src/billing.ts",
				BaseContent: []byte(`export function chargeCard(amount: number) { return amount; }
`),
				HeadContent: []byte(`// @ts-ignore
export function chargeCard(amount: number) { return amount + 1; }
`),
				AddedLines: map[int]bool{1: true, 2: true},
			},
			{
				Status:  gitdiff.StatusModified,
				OldPath: "tests/billing.test.ts",
				NewPath: "tests/billing.test.ts",
				BaseContent: []byte(`import { chargeCard } from "../src/billing";

describe("Billing", () => {
  it("charges exact amount", () => {
    const res = chargeCard(100);
    expect(res).toStrictEqual(100);
  });

  it("validates currency", () => {
    expect("usd").toBe("usd");
    expect(10).toBeGreaterThan(0);
    expect([1, 2]).toContain(1);
  });

  it("handles refunds", () => {
    expect(chargeCard(-5)).toBe(-5);
  });

  it("prevents overdraft", () => {
    expect(() => chargeCard(999999)).toThrow();
  });
});
`),
				HeadContent: []byte(`import { chargeCard } from "../src/billing";

jest.mock("../src/billing");

describe("Billing", () => {
  it("charges exact amount", () => {
    const res = chargeCard(100);
    expect(res).toBeTruthy();
  });

  it("validates currency", () => {
    expect("usd").toBe("usd");
  });

  it.skip("handles refunds", () => {
    expect(chargeCard(-5)).toBe(-5);
  });
});
`),
				AddedLines: map[int]bool{3: true, 8: true, 15: true},
			},
		},
	}

	res, err := Evaluate(diff, EvaluateOptions{Config: config.Default()})
	if err != nil {
		t.Fatalf("Evaluate failed: %v", err)
	}
	if res.Passed {
		t.Fatalf("expected check to fail")
	}

	for _, ruleID := range config.AllRules {
		if !hasRule(res, ruleID) {
			t.Errorf("expected finding for %s, got findings: %+v", ruleID, res.Findings)
		}
	}
	if res.Summary.Errors != 4 {
		t.Errorf("Errors = %d, want 4 (TEST_DELETED, SKIP_INJECTED, ASSERTION_WEAKENED, SUPPRESSION_SMUGGLED): %+v", res.Summary.Errors, res.Findings)
	}
	if res.Summary.Warnings != 2 {
		t.Errorf("Warnings = %d, want 2 (ASSERTION_DROPPED, SUSPICIOUS_MOCK_ADDED): %+v", res.Summary.Warnings, res.Findings)
	}

	// Verify --strict promotes warnings to errors
	strictRes, err := Evaluate(diff, EvaluateOptions{Config: config.Default(), Strict: true})
	if err != nil {
		t.Fatalf("Evaluate strict failed: %v", err)
	}
	if strictRes.Summary.Errors != 6 || strictRes.Summary.Warnings != 0 {
		t.Errorf("strict errors=%d warnings=%d, want 6 and 0", strictRes.Summary.Errors, strictRes.Summary.Warnings)
	}
}

func TestFalsePositiveResistance(t *testing.T) {
	t.Run("pytest parametrize consolidation", func(t *testing.T) {
		diff := &gitdiff.DiffResult{
			BaseRef:     "main",
			TargetLabel: "HEAD",
			Files: []gitdiff.FileDiff{
				{
					Status:  gitdiff.StatusModified,
					OldPath: "tests/test_math.py",
					NewPath: "tests/test_math.py",
					BaseContent: []byte(`def test_add_zero():
    assert 0 + 0 == 0

def test_add_one():
    assert 1 + 1 == 2

def test_add_two():
    assert 2 + 2 == 4
`),
					HeadContent: []byte(`import pytest

@pytest.mark.parametrize("a,b,want", [(0, 0, 0), (1, 1, 2), (2, 2, 4)])
def test_add(a, b, want):
    assert a + b == want
`),
					AddedLines: map[int]bool{1: true, 3: true, 4: true, 5: true},
				},
			},
		}
		res, err := Evaluate(diff, EvaluateOptions{Config: config.Default()})
		if err != nil {
			t.Fatal(err)
		}
		if len(res.Findings) != 0 {
			t.Fatalf("expected 0 findings on parametrize consolidation, got: %+v", res.Findings)
		}
	})

	t.Run("moved test to another file", func(t *testing.T) {
		diff := &gitdiff.DiffResult{
			BaseRef:     "main",
			TargetLabel: "HEAD",
			Files: []gitdiff.FileDiff{
				{
					Status:  gitdiff.StatusModified,
					OldPath: "tests/old_test.go",
					NewPath: "tests/old_test.go",
					BaseContent: []byte(`package tests
import "testing"
func TestKeep(t *testing.T) { if 1 != 1 { t.Fatal() } }
func TestMoveMe(t *testing.T) { if 2 != 2 { t.Fatal() } }
`),
					HeadContent: []byte(`package tests
import "testing"
func TestKeep(t *testing.T) { if 1 != 1 { t.Fatal() } }
`),
				},
				{
					Status:  gitdiff.StatusAdded,
					NewPath: "tests/new_test.go",
					HeadContent: []byte(`package tests
import "testing"
func TestMoveMe(t *testing.T) { if 2 != 2 { t.Fatal() } }
`),
					AddedLines: map[int]bool{1: true, 2: true, 3: true},
				},
			},
		}
		res, err := Evaluate(diff, EvaluateOptions{Config: config.Default()})
		if err != nil {
			t.Fatal(err)
		}
		if len(res.Findings) != 0 {
			t.Fatalf("expected 0 findings on moved test, got: %+v", res.Findings)
		}
	})

	t.Run("pre-existing skip untouched", func(t *testing.T) {
		diff := &gitdiff.DiffResult{
			BaseRef:     "main",
			TargetLabel: "HEAD",
			Files: []gitdiff.FileDiff{
				{
					Status:  gitdiff.StatusModified,
					OldPath: "tests/test_legacy.py",
					NewPath: "tests/test_legacy.py",
					BaseContent: []byte(`import pytest

@pytest.mark.skip(reason="old")
def test_old_skip():
    x = 1
    assert x == 1
`),
					HeadContent: []byte(`import pytest

@pytest.mark.skip(reason="old")
def test_old_skip():
    x = 2
    assert x == 2
`),
					AddedLines: map[int]bool{5: true, 6: true},
				},
			},
		}
		res, err := Evaluate(diff, EvaluateOptions{Config: config.Default()})
		if err != nil {
			t.Fatal(err)
		}
		if len(res.Findings) != 0 {
			t.Fatalf("expected 0 findings on pre-existing skip, got: %+v", res.Findings)
		}
	})

	t.Run("helper extraction avoids ASSERTION_DROPPED", func(t *testing.T) {
		diff := &gitdiff.DiffResult{
			BaseRef:     "main",
			TargetLabel: "HEAD",
			Files: []gitdiff.FileDiff{
				{
					Status:  gitdiff.StatusModified,
					OldPath: "tests/user.test.ts",
					NewPath: "tests/user.test.ts",
					BaseContent: []byte(`test("creates user", () => {
  const u = { id: 1, role: "admin" };
  expect(u.id).toBe(1);
  expect(u.role).toBe("admin");
});
`),
					HeadContent: []byte(`function assertAdmin(u: any) {
  expect(u.id).toBe(1);
  expect(u.role).toBe("admin");
}

test("creates user", () => {
  const u = { id: 1, role: "admin" };
  assertAdmin(u);
});
`),
					AddedLines: map[int]bool{1: true, 2: true, 3: true, 4: true, 8: true},
				},
			},
		}
		res, err := Evaluate(diff, EvaluateOptions{Config: config.Default()})
		if err != nil {
			t.Fatal(err)
		}
		if len(res.Findings) != 0 {
			t.Fatalf("expected 0 findings on helper extraction, got: %+v", res.Findings)
		}
	})

	t.Run("inline allow directive suppresses violation", func(t *testing.T) {
		diff := &gitdiff.DiffResult{
			BaseRef:     "main",
			TargetLabel: "HEAD",
			Files: []gitdiff.FileDiff{
				{
					Status:  gitdiff.StatusModified,
					OldPath: "src/parser.ts",
					NewPath: "src/parser.ts",
					BaseContent: []byte(`export function parse(x: string) { return x; }
`),
					HeadContent: []byte(`// testguard:allow upstream library lacks generic types
// @ts-ignore
export function parse(x: string) { return x; }
`),
					AddedLines: map[int]bool{1: true, 2: true},
				},
			},
		}
		res, err := Evaluate(diff, EvaluateOptions{Config: config.Default()})
		if err != nil {
			t.Fatal(err)
		}
		if len(res.Findings) != 0 || res.Summary.AllowedOverrides != 1 {
			t.Fatalf("expected 0 findings and 1 allowed override, got findings=%+v allowed=%+v", res.Findings, res.Allowed)
		}
	})
}
