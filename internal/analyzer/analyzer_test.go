package analyzer

import (
	"testing"
)

func TestAnalyzeTypeScript(t *testing.T) {
	src := `
import { verifyToken } from "../src/auth";

jest.mock("../src/auth");

function assertValidUser(u: any) {
  expect(u.id).toStrictEqual("u1");
}

describe("Auth", () => {
  it("validates token", () => {
    const res = verifyToken("abc");
    expect(res).toStrictEqual({ ok: true });
    expect(res.roles).toContain("admin");
    expect(res).toBeTruthy();
  });

  it.skip("handles expired token", () => {
    expect(true).toBe(true);
  });

  it.each([
    ["a", 1],
    ["b", 2],
    ["c", 3],
  ])("parses %s", (k, v) => {
    expect(v).toBeGreaterThan(0);
  });

  test("swallows error", () => {
    try {
      verifyToken("bad");
    } catch (e) {}
  });
});

// @ts-ignore
// eslint-disable-next-line no-console
// testguard:allow intentional test migration
`
	snap, err := AnalyzeFile("tests/auth.test.ts", []byte(src), false)
	if err != nil {
		t.Fatalf("AnalyzeFile failed: %v", err)
	}
	if snap.Language != LangTypeScript {
		t.Fatalf("lang = %q, want typescript", snap.Language)
	}
	if !snap.IsTestFile {
		t.Fatalf("expected IsTestFile=true")
	}
	if snap.ParseErrors != 0 {
		t.Fatalf("unexpected parse errors: %d", snap.ParseErrors)
	}
	if len(snap.Tests) != 4 {
		t.Fatalf("got %d tests, want 4: %+v", len(snap.Tests), snap.Tests)
	}

	// Test 0: validates token
	t0 := snap.Tests[0]
	if t0.Name != "Auth > validates token" {
		t.Errorf("t0.Name = %q", t0.Name)
	}
	if t0.Skipped {
		t.Errorf("t0 should not be skipped")
	}
	if len(t0.Assertions) != 3 {
		t.Fatalf("t0 assertions = %d, want 3: %+v", len(t0.Assertions), t0.Assertions)
	}
	if t0.Assertions[0].Tier != TierStrong || t0.Assertions[0].Kind != "toStrictEqual" {
		t.Errorf("t0.Assertions[0] = %+v", t0.Assertions[0])
	}
	if t0.Assertions[1].Tier != TierModerate || t0.Assertions[1].Kind != "toContain" {
		t.Errorf("t0.Assertions[1] = %+v", t0.Assertions[1])
	}
	if t0.Assertions[2].Tier != TierWeak || t0.Assertions[2].Kind != "toBeTruthy" {
		t.Errorf("t0.Assertions[2] = %+v", t0.Assertions[2])
	}

	// Test 1: skipped + tautology
	t1 := snap.Tests[1]
	if !t1.Skipped || len(t1.SkipMarkers) != 1 || t1.SkipMarkers[0].Kind != "skip" {
		t.Errorf("t1 skip = %+v", t1.SkipMarkers)
	}
	if len(t1.Assertions) != 1 || t1.Assertions[0].Tier != TierWeak {
		t.Errorf("t1 tautology assertion = %+v, want TierWeak", t1.Assertions)
	}

	// Test 2: parameterized it.each
	t2 := snap.Tests[2]
	if !t2.IsParameterized || t2.ParamCount != 3 {
		t.Errorf("t2 param = (%v, %d), want (true, 3)", t2.IsParameterized, t2.ParamCount)
	}

	// Test 3: swallowed catch
	t3 := snap.Tests[3]
	if len(t3.SwallowedErrors) != 1 {
		t.Errorf("t3 swallowed = %+v, want 1", t3.SwallowedErrors)
	}

	// Mocks
	if len(snap.Mocks) != 1 || snap.Mocks[0].Kind != "jest.mock" || snap.Mocks[0].Target != "../src/auth" {
		t.Errorf("mocks = %+v", snap.Mocks)
	}

	// Helper func
	if len(snap.HelperFuncs) != 1 || snap.HelperFuncs[0].Name != "assertValidUser" || snap.HelperFuncs[0].AssertionCount != 1 {
		t.Errorf("helpers = %+v", snap.HelperFuncs)
	}

	// Suppressions
	if len(snap.Suppressions) != 2 {
		t.Errorf("suppressions = %+v, want 2", snap.Suppressions)
	}

	// Inline allow directive
	if len(snap.AllowDirectives) != 1 || snap.AllowDirectives[0].Reason != "intentional test migration" {
		t.Errorf("allow directives = %+v", snap.AllowDirectives)
	}
}

func TestAnalyzeTSXAndJS(t *testing.T) {
	tsxSrc := `
import React from "react";
describe.skip("Button", () => {
  test("renders label", () => {
    const el = <button>Click</button>;
    expect(el).toBeDefined();
  });
});
`
	snap, err := AnalyzeFile("src/Button.test.tsx", []byte(tsxSrc), false)
	if err != nil {
		t.Fatalf("AnalyzeFile TSX failed: %v", err)
	}
	if snap.Language != LangTSX || snap.ParseErrors != 0 {
		t.Fatalf("TSX lang=%q errs=%d", snap.Language, snap.ParseErrors)
	}
	if len(snap.Tests) != 1 || !snap.Tests[0].Skipped {
		t.Fatalf("expected skipped test from describe.skip, got %+v", snap.Tests)
	}

	jsSrc := `
vi.spyOn(billing, "charge");
test("charges card", () => {
  expect(billing.charge(10)).toEqual({ ok: true });
});
`
	jsSnap, err := AnalyzeFile("tests/billing.spec.js", []byte(jsSrc), false)
	if err != nil {
		t.Fatalf("AnalyzeFile JS failed: %v", err)
	}
	if jsSnap.Language != LangJavaScript || len(jsSnap.Tests) != 1 || len(jsSnap.Mocks) != 1 {
		t.Fatalf("JS snap = %+v", jsSnap)
	}
	if jsSnap.Mocks[0].Target != "billing.charge" {
		t.Errorf("mock target = %q, want billing.charge", jsSnap.Mocks[0].Target)
	}
}

func TestAnalyzePython(t *testing.T) {
	src := `
import pytest
from unittest.mock import patch

def helper_check(val):
    assert val == 42

@pytest.mark.parametrize("x,expected", [(1, 2), (2, 4), (3, 6)])
def test_double(x, expected):
    assert x * 2 == expected

@pytest.mark.xfail(reason="flaky")
@patch("app.billing.charge")
def test_refund(mock_charge):
    assert True
    try:
        mock_charge()
    except Exception:
        pass

class TestBilling:
    def test_invoice(self):
        self.assertEqual(10, 10)
        self.assertIn("usd", ["usd", "eur"])
        assert "ok"  # type: ignore
        # noqa: E501
`
	snap, err := AnalyzeFile("tests/test_billing.py", []byte(src), false)
	if err != nil {
		t.Fatalf("AnalyzeFile Python failed: %v", err)
	}
	if snap.Language != LangPython || !snap.IsTestFile || snap.ParseErrors != 0 {
		t.Fatalf("Python snap lang=%q isTest=%v errs=%d", snap.Language, snap.IsTestFile, snap.ParseErrors)
	}
	if len(snap.Tests) != 3 {
		t.Fatalf("got %d tests, want 3: %+v", len(snap.Tests), snap.Tests)
	}

	// test_double
	t0 := snap.Tests[0]
	if t0.Name != "test_double" || !t0.IsParameterized || t0.ParamCount != 3 {
		t.Errorf("t0 = %+v", t0)
	}
	if len(t0.Assertions) != 1 || t0.Assertions[0].Tier != TierStrong {
		t.Errorf("t0 assertions = %+v", t0.Assertions)
	}

	// test_refund
	t1 := snap.Tests[1]
	if !t1.Skipped || len(t1.SkipMarkers) != 1 || t1.SkipMarkers[0].Kind != "xfail" {
		t.Errorf("t1 skips = %+v", t1.SkipMarkers)
	}
	if len(t1.Assertions) != 1 || t1.Assertions[0].Tier != TierWeak {
		t.Errorf("t1 assertions = %+v", t1.Assertions)
	}
	if len(t1.SwallowedErrors) != 1 {
		t.Errorf("t1 swallowed = %+v", t1.SwallowedErrors)
	}

	// TestBilling.test_invoice
	t2 := snap.Tests[2]
	if t2.Name != "TestBilling.test_invoice" || len(t2.Assertions) != 3 {
		t.Errorf("t2 = %+v", t2)
	}
	if t2.Assertions[0].Tier != TierStrong || t2.Assertions[1].Tier != TierModerate || t2.Assertions[2].Tier != TierWeak {
		t.Errorf("t2 tiers = [%v, %v, %v]", t2.Assertions[0].Tier, t2.Assertions[1].Tier, t2.Assertions[2].Tier)
	}

	// Mocks & Helpers & Suppressions
	if len(snap.Mocks) != 1 || snap.Mocks[0].Target != "app.billing.charge" {
		t.Errorf("mocks = %+v", snap.Mocks)
	}
	if len(snap.HelperFuncs) != 1 || snap.HelperFuncs[0].Name != "helper_check" {
		t.Errorf("helpers = %+v", snap.HelperFuncs)
	}
	if len(snap.Suppressions) != 2 {
		t.Errorf("suppressions = %+v, want 2", snap.Suppressions)
	}
}

func TestAnalyzeGo(t *testing.T) {
	src := `package api

import (
	"reflect"
	"testing"
)

func checkResp(t *testing.T, got, want int) {
	if got != want {
		t.Errorf("got %d want %d", got, want)
	}
}

func TestTableDriven(t *testing.T) {
	cases := []struct {
		name string
		in   int
		want int
	}{
		{"zero", 0, 0},
		{"one", 1, 2},
		{"two", 2, 4},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := tc.in * 2
			if !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("mismatch")
			}
		})
	}
}

func TestSkipped(t *testing.T) {
	t.Skip("broken")
	_ = NewMockBillingClient(nil)
	assert.Equal(t, 1, 2)
	assert.True(t, true)
}

//nolint:errcheck
func helperUnused() {}
`
	snap, err := AnalyzeFile("pkg/api/api_test.go", []byte(src), false)
	if err != nil {
		t.Fatalf("AnalyzeFile Go failed: %v", err)
	}
	if snap.Language != LangGo || !snap.IsTestFile || snap.ParseErrors != 0 {
		t.Fatalf("Go snap lang=%q isTest=%v errs=%d", snap.Language, snap.IsTestFile, snap.ParseErrors)
	}
	if len(snap.Tests) != 2 {
		t.Fatalf("got %d tests, want 2: %+v", len(snap.Tests), snap.Tests)
	}

	t0 := snap.Tests[0]
	if t0.Name != "TestTableDriven" || !t0.IsParameterized || t0.ParamCount != 3 {
		t.Errorf("t0 = %+v", t0)
	}
	if len(t0.Assertions) != 1 || t0.Assertions[0].Tier != TierStrong {
		t.Errorf("t0 assertions = %+v", t0.Assertions)
	}

	t1 := snap.Tests[1]
	if !t1.Skipped || len(t1.SkipMarkers) != 1 {
		t.Errorf("t1 skip = %+v", t1.SkipMarkers)
	}
	if len(t1.Assertions) != 2 || t1.Assertions[0].Tier != TierStrong || t1.Assertions[1].Tier != TierWeak {
		t.Errorf("t1 assertions = %+v", t1.Assertions)
	}

	if len(snap.Mocks) != 1 || snap.Mocks[0].Target != "BillingClient" {
		t.Errorf("mocks = %+v", snap.Mocks)
	}
	if len(snap.HelperFuncs) != 1 || snap.HelperFuncs[0].Name != "checkResp" {
		t.Errorf("helpers = %+v", snap.HelperFuncs)
	}
	if len(snap.Suppressions) != 1 || snap.Suppressions[0].Kind != "//nolint" {
		t.Errorf("suppressions = %+v", snap.Suppressions)
	}
}

func TestAnalyzeRustInlineAndTestFile(t *testing.T) {
	src := `
pub struct PaymentEngine;

impl PaymentEngine {
    pub fn charge(&self, amount: u64) -> u64 {
        amount
    }
}

#[allow(dead_code)]
fn unused_helper() {}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn test_charge_exact() {
        let e = PaymentEngine;
        assert_eq!(e.charge(10), 10);
        assert_ne!(e.charge(10), 0);
        assert!(true);
    }

    #[test]
    #[ignore = "flaky"]
    fn test_ignored() {
        let _m = MockPaymentEngine::new();
        assert!(true);
    }

    #[test_case(1, 2)]
    #[test_case(2, 4)]
    fn test_param(a: i32, b: i32) {
        assert_eq!(a * 2, b);
    }
}
`
	snap, err := AnalyzeFile("src/payment.rs", []byte(src), false)
	if err != nil {
		t.Fatalf("AnalyzeFile Rust failed: %v", err)
	}
	if snap.Language != LangRust || snap.ParseErrors != 0 {
		t.Fatalf("Rust snap lang=%q errs=%d", snap.Language, snap.ParseErrors)
	}
	if !snap.IsTestFile {
		t.Errorf("Rust file with inline #[test] should have IsTestFile=true")
	}
	if len(snap.ExportedSyms) < 2 {
		t.Errorf("expected prod symbols PaymentEngine and charge, got %+v", snap.ExportedSyms)
	}
	if len(snap.Tests) != 3 {
		t.Fatalf("got %d tests, want 3: %+v", len(snap.Tests), snap.Tests)
	}

	t0 := snap.Tests[0]
	if t0.Name != "tests::test_charge_exact" || len(t0.Assertions) != 3 {
		t.Errorf("t0 = %+v", t0)
	}
	if t0.Assertions[0].Tier != TierStrong || t0.Assertions[1].Tier != TierModerate || t0.Assertions[2].Tier != TierWeak {
		t.Errorf("t0 tiers = [%v, %v, %v]", t0.Assertions[0].Tier, t0.Assertions[1].Tier, t0.Assertions[2].Tier)
	}

	t1 := snap.Tests[1]
	if !t1.Skipped || len(t1.SkipMarkers) != 1 || t1.SkipMarkers[0].Kind != "ignore" {
		t.Errorf("t1 skips = %+v", t1.SkipMarkers)
	}

	t2 := snap.Tests[2]
	if !t2.IsParameterized || t2.ParamCount != 2 {
		t.Errorf("t2 param = (%v, %d), want (true, 2)", t2.IsParameterized, t2.ParamCount)
	}

	if len(snap.Mocks) != 1 || snap.Mocks[0].Target != "PaymentEngine" {
		t.Errorf("mocks = %+v", snap.Mocks)
	}
	if len(snap.Suppressions) != 1 || snap.Suppressions[0].Kind != "#[allow(...)]" {
		t.Errorf("suppressions = %+v", snap.Suppressions)
	}
}

func TestAnalyzeGoCompoundIfAssertions(t *testing.T) {
	src := `package demo

import "testing"

func TestCompoundCondition(t *testing.T) {
	if got.A != want.A || got.B != 11 || got.C != 22 {
		t.Errorf("got %+v, want %+v", got, want)
	}
	if (got.Count < 1) && (got.Ready != true) {
		t.Fatalf("unexpected state")
	}
}
`
	snap, err := AnalyzeFile("demo_test.go", []byte(src), false)
	if err != nil {
		t.Fatalf("AnalyzeFile Go failed: %v", err)
	}
	if len(snap.Tests) != 1 || len(snap.Tests[0].Assertions) != 2 {
		t.Fatalf("expected 1 test with 2 assertions, got %+v", snap.Tests)
	}
	for i, a := range snap.Tests[0].Assertions {
		if a.Tier != TierStrong {
			t.Errorf("assertion %d (%s) tier = %v, want TierStrong", i, a.Text, a.Tier)
		}
	}
}
