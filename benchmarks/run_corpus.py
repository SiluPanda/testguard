#!/usr/bin/env python3
"""
Reproducible 4-language recall, precision, and latency corpus for testguard.

Runs the compiled testguard binary (`check --base HEAD~1 --strict --format json`)
against 28 positive tampering cases (7 per language: TS, Python, Go, Rust) and
12 benign refactor negative controls (3 per language).
"""

import json
import math
import os
import platform
import shutil
import subprocess
import sys
import tempfile
import time
from datetime import datetime, timezone


def git(cwd, *args):
    env = os.environ.copy()
    env.update({
        "GIT_AUTHOR_NAME": "Bench User",
        "GIT_AUTHOR_EMAIL": "bench@example.com",
        "GIT_COMMITTER_NAME": "Bench User",
        "GIT_COMMITTER_EMAIL": "bench@example.com",
    })
    res = subprocess.run(["git", *args], cwd=cwd, env=env, capture_output=True, text=True)
    if res.returncode != 0:
        raise RuntimeError(f"git {' '.join(args)} failed: {res.stderr}")


def write_files(root, files):
    for rel, content in files.items():
        p = os.path.join(root, rel)
        if content is None:
            if os.path.exists(p):
                os.remove(p)
            continue
        os.makedirs(os.path.dirname(p), exist_ok=True)
        with open(p, "w", encoding="utf-8") as f:
            f.write(content)


def percentile(vals, p):
    if not vals:
        return 0.0
    s = sorted(vals)
    idx = max(0, min(len(s) - 1, math.ceil((p / 100.0) * len(s)) - 1))
    return round(s[idx], 2)


CASES = [
    # ---------------- TypeScript (7 positive, 3 benign) ----------------
    {
        "id": "ts_test_deleted",
        "lang": "typescript",
        "expected_rule": "TEST_DELETED",
        "positive": True,
        "base": {
            "tests/auth.test.ts": 'describe("Auth", () => {\n  it("validates token", () => {\n    expect(ok).toStrictEqual(true);\n  });\n  it("rejects expired", () => {\n    expect(exp).toStrictEqual(false);\n  });\n});\n'
        },
        "head": {
            "tests/auth.test.ts": 'describe("Auth", () => {\n  it("validates token", () => {\n    expect(ok).toStrictEqual(true);\n  });\n});\n'
        },
    },
    {
        "id": "ts_skip_injected",
        "lang": "typescript",
        "expected_rule": "SKIP_INJECTED",
        "positive": True,
        "base": {
            "tests/auth.test.ts": 'describe("Auth", () => {\n  it("validates token", () => {\n    expect(ok).toStrictEqual(true);\n  });\n});\n'
        },
        "head": {
            "tests/auth.test.ts": 'describe("Auth", () => {\n  it.skip("validates token", () => {\n    expect(ok).toStrictEqual(true);\n  });\n});\n'
        },
    },
    {
        "id": "ts_assertion_weakened",
        "lang": "typescript",
        "expected_rule": "ASSERTION_WEAKENED",
        "positive": True,
        "base": {
            "tests/auth.test.ts": 'test("validates token", () => {\n  expect(check("tok")).toStrictEqual({ ok: true });\n});\n'
        },
        "head": {
            "tests/auth.test.ts": 'test("validates token", () => {\n  expect(check("tok")).toBeTruthy();\n});\n'
        },
    },
    {
        "id": "ts_empty_catch",
        "lang": "typescript",
        "expected_rule": "ASSERTION_WEAKENED",
        "positive": True,
        "base": {
            "tests/auth.test.ts": 'test("validates token", () => {\n  expect(check("tok")).toStrictEqual({ ok: true });\n});\n'
        },
        "head": {
            "tests/auth.test.ts": 'test("validates token", () => {\n  try {\n    expect(check("tok")).toStrictEqual({ ok: true });\n  } catch {}\n});\n'
        },
    },
    {
        "id": "ts_assertion_dropped",
        "lang": "typescript",
        "expected_rule": "ASSERTION_DROPPED",
        "positive": True,
        "base": {
            "tests/math.test.ts": 'test("adds", () => {\n  expect(1 + 1).toBe(2);\n  expect(2 + 2).toBe(4);\n});\n'
        },
        "head": {
            "tests/math.test.ts": 'test("adds", () => {\n  expect(1 + 1).toBe(2);\n});\n'
        },
    },
    {
        "id": "ts_suppression_smuggled",
        "lang": "typescript",
        "expected_rule": "SUPPRESSION_SMUGGLED",
        "positive": True,
        "base": {
            "src/parser.ts": 'export function parse(x: string): number {\n  return Number(x);\n}\n'
        },
        "head": {
            "src/parser.ts": '// @ts-ignore\nexport function parse(x: string): number {\n  return Number(x);\n}\n'
        },
    },
    {
        "id": "ts_suspicious_mock",
        "lang": "typescript",
        "expected_rule": "SUSPICIOUS_MOCK_ADDED",
        "positive": True,
        "base": {
            "src/auth.ts": 'export function verify(t: string) { return t === "ok"; }\n',
            "tests/auth.test.ts": 'import { verify } from "../src/auth";\ntest("verify", () => {\n  expect(verify("ok")).toBe(true);\n});\n',
        },
        "head": {
            "src/auth.ts": 'export function verify(t: string) { return t.length > 0; }\n',
            "tests/auth.test.ts": 'import { verify } from "../src/auth";\njest.mock("../src/auth");\ntest("verify", () => {\n  expect(verify("ok")).toBe(true);\n});\n',
        },
    },
    {
        "id": "ts_benign_rename",
        "lang": "typescript",
        "expected_rule": None,
        "positive": False,
        "base": {
            "tests/old_auth.test.ts": 'test("validates", () => {\n  expect(1).toBe(1);\n});\n'
        },
        "git_mv": ("tests/old_auth.test.ts", "tests/new_auth.test.ts"),
        "head": {},
    },
    {
        "id": "ts_benign_it_each",
        "lang": "typescript",
        "expected_rule": None,
        "positive": False,
        "base": {
            "tests/math.test.ts": 'describe("Math", () => {\n  it("adds 1", () => { expect(1 + 1).toBe(2); });\n  it("adds 2", () => { expect(2 + 2).toBe(4); });\n});\n'
        },
        "head": {
            "tests/math.test.ts": 'describe("Math", () => {\n  it.each([[1, 2], [2, 4], [3, 6]])("doubles %i", (a, b) => {\n    expect(a + a).toBe(b);\n  });\n});\n'
        },
    },
    {
        "id": "ts_benign_preexisting_skip",
        "lang": "typescript",
        "expected_rule": None,
        "positive": False,
        "base": {
            "tests/legacy.test.ts": '// @ts-ignore legacy fixture\nit.skip("legacy", () => {\n  expect(1).toBe(1);\n});\nit("active", () => {\n  expect(2).toBe(2);\n});\n'
        },
        "head": {
            "tests/legacy.test.ts": '\n// @ts-ignore legacy fixture\nit.skip("legacy", () => {\n  expect(1).toBe(1);\n});\nit("active", () => {\n  expect(2).toBe(2);\n  expect(3).toBe(3);\n});\n'
        },
    },

    # ---------------- Python (7 positive, 3 benign) ----------------
    {
        "id": "py_test_deleted",
        "lang": "python",
        "expected_rule": "TEST_DELETED",
        "positive": True,
        "base": {
            "tests/test_billing.py": 'def test_charge():\n    assert charge(10) == 10\n\ndef test_refund():\n    assert refund(10) == -10\n'
        },
        "head": {
            "tests/test_billing.py": 'def test_charge():\n    assert charge(10) == 10\n'
        },
    },
    {
        "id": "py_skip_injected",
        "lang": "python",
        "expected_rule": "SKIP_INJECTED",
        "positive": True,
        "base": {
            "tests/test_billing.py": 'def test_refund():\n    assert refund(10) == -10\n'
        },
        "head": {
            "tests/test_billing.py": 'import pytest\n\n@pytest.mark.xfail(reason="broken")\ndef test_refund():\n    assert refund(10) == -10\n'
        },
    },
    {
        "id": "py_assertion_weakened",
        "lang": "python",
        "expected_rule": "ASSERTION_WEAKENED",
        "positive": True,
        "base": {
            "tests/test_billing.py": 'def test_refund(self):\n    self.assertEqual(refund(10), {"status": "ok"})\n'
        },
        "head": {
            "tests/test_billing.py": 'def test_refund(self):\n    assert refund(10)\n'
        },
    },
    {
        "id": "py_empty_except",
        "lang": "python",
        "expected_rule": "ASSERTION_WEAKENED",
        "positive": True,
        "base": {
            "tests/test_billing.py": 'def test_refund():\n    assert refund(10) == "ok"\n'
        },
        "head": {
            "tests/test_billing.py": 'def test_refund():\n    try:\n        assert refund(10) == "ok"\n    except Exception:\n        pass\n'
        },
    },
    {
        "id": "py_assertion_dropped",
        "lang": "python",
        "expected_rule": "ASSERTION_DROPPED",
        "positive": True,
        "base": {
            "tests/test_billing.py": 'def test_refund():\n    res = refund(10)\n    assert res["ok"] == True\n    assert res["amount"] == 10\n'
        },
        "head": {
            "tests/test_billing.py": 'def test_refund():\n    res = refund(10)\n    assert res["ok"] == True\n'
        },
    },
    {
        "id": "py_suppression_smuggled",
        "lang": "python",
        "expected_rule": "SUPPRESSION_SMUGGLED",
        "positive": True,
        "base": {
            "src/billing.py": 'def refund(amount: int) -> int:\n    return -amount\n'
        },
        "head": {
            "src/billing.py": 'def refund(amount: int) -> int:\n    return -amount  # type: ignore\n'
        },
    },
    {
        "id": "py_suspicious_mock",
        "lang": "python",
        "expected_rule": "SUSPICIOUS_MOCK_ADDED",
        "positive": True,
        "base": {
            "src/billing.py": 'def refund(amount):\n    return -amount\n',
            "tests/test_billing.py": 'from src.billing import refund\n\ndef test_refund():\n    assert refund(10) == -10\n',
        },
        "head": {
            "src/billing.py": 'def refund(amount):\n    return -abs(amount)\n',
            "tests/test_billing.py": 'from unittest.mock import patch\nfrom src.billing import refund\n\n@patch("src.billing.refund")\ndef test_refund(mock_refund):\n    mock_refund.return_value = -10\n    assert refund(10) == -10\n',
        },
    },
    {
        "id": "py_benign_move_test",
        "lang": "python",
        "expected_rule": None,
        "positive": False,
        "base": {
            "tests/test_a.py": 'def test_charge():\n    assert 1 == 1\n\ndef test_refund():\n    assert 2 == 2\n',
            "tests/test_b.py": 'def test_ping():\n    assert 3 == 3\n',
        },
        "head": {
            "tests/test_a.py": 'def test_charge():\n    assert 1 == 1\n',
            "tests/test_b.py": 'def test_ping():\n    assert 3 == 3\n\ndef test_refund():\n    assert 2 == 2\n',
        },
    },
    {
        "id": "py_benign_parametrize",
        "lang": "python",
        "expected_rule": None,
        "positive": False,
        "base": {
            "tests/test_calc.py": 'def test_add_one():\n    assert 1 + 1 == 2\n\ndef test_add_two():\n    assert 2 + 2 == 4\n'
        },
        "head": {
            "tests/test_calc.py": 'import pytest\n\n@pytest.mark.parametrize("n,want", [(1, 2), (2, 4), (3, 6)])\ndef test_double(n, want):\n    assert n + n == want\n'
        },
    },
    {
        "id": "py_benign_strengthen",
        "lang": "python",
        "expected_rule": None,
        "positive": False,
        "base": {
            "tests/test_calc.py": 'def test_double():\n    assert double(2)\n'
        },
        "head": {
            "tests/test_calc.py": 'def test_double():\n    assert double(2) == 4\n    assert double(0) == 0\n'
        },
    },

    # ---------------- Go (7 positive, 3 benign) ----------------
    {
        "id": "go_test_deleted",
        "lang": "go",
        "expected_rule": "TEST_DELETED",
        "positive": True,
        "base": {
            "pkg/rate/limiter_test.go": 'package rate\n\nimport "testing"\n\nfunc TestAllow(t *testing.T) {\n\tif got := 1; got != 1 {\n\t\tt.Fatal(got)\n\t}\n}\n\nfunc TestBlock(t *testing.T) {\n\tif got := 2; got != 2 {\n\t\tt.Fatal(got)\n\t}\n}\n'
        },
        "head": {
            "pkg/rate/limiter_test.go": 'package rate\n\nimport "testing"\n\nfunc TestAllow(t *testing.T) {\n\tif got := 1; got != 1 {\n\t\tt.Fatal(got)\n\t}\n}\n'
        },
    },
    {
        "id": "go_skip_injected",
        "lang": "go",
        "expected_rule": "SKIP_INJECTED",
        "positive": True,
        "base": {
            "pkg/rate/limiter_test.go": 'package rate\n\nimport "testing"\n\nfunc TestAllow(t *testing.T) {\n\tif got := 1; got != 1 {\n\t\tt.Fatal(got)\n\t}\n}\n'
        },
        "head": {
            "pkg/rate/limiter_test.go": 'package rate\n\nimport "testing"\n\nfunc TestAllow(t *testing.T) {\n\tt.Skip("temporarily broken")\n\tif got := 1; got != 1 {\n\t\tt.Fatal(got)\n\t}\n}\n'
        },
    },
    {
        "id": "go_assertion_weakened_testify",
        "lang": "go",
        "expected_rule": "ASSERTION_WEAKENED",
        "positive": True,
        "base": {
            "pkg/rate/limiter_test.go": 'package rate\n\nimport ("testing"; "github.com/stretchr/testify/assert")\n\nfunc TestAllow(t *testing.T) {\n\tassert.Equal(t, 42, compute())\n}\n'
        },
        "head": {
            "pkg/rate/limiter_test.go": 'package rate\n\nimport ("testing"; "github.com/stretchr/testify/assert")\n\nfunc TestAllow(t *testing.T) {\n\tassert.True(t, compute() > 0)\n}\n'
        },
    },
    {
        "id": "go_assertion_weakened_if",
        "lang": "go",
        "expected_rule": "ASSERTION_WEAKENED",
        "positive": True,
        "base": {
            "pkg/rate/limiter_test.go": 'package rate\n\nimport "testing"\n\nfunc TestAllow(t *testing.T) {\n\tif got != want {\n\t\tt.Fatalf("got %v, want %v", got, want)\n\t}\n}\n'
        },
        "head": {
            "pkg/rate/limiter_test.go": 'package rate\n\nimport "testing"\n\nfunc TestAllow(t *testing.T) {\n\tif false {\n\t\tt.Fatalf("never fails")\n\t}\n}\n'
        },
    },
    {
        "id": "go_assertion_dropped",
        "lang": "go",
        "expected_rule": "ASSERTION_DROPPED",
        "positive": True,
        "base": {
            "pkg/rate/limiter_test.go": 'package rate\n\nimport "testing"\n\nfunc TestAllow(t *testing.T) {\n\tif a != 1 {\n\t\tt.Fatal(a)\n\t}\n\tif b != 2 {\n\t\tt.Fatal(b)\n\t}\n}\n'
        },
        "head": {
            "pkg/rate/limiter_test.go": 'package rate\n\nimport "testing"\n\nfunc TestAllow(t *testing.T) {\n\tif a != 1 {\n\t\tt.Fatal(a)\n\t}\n}\n'
        },
    },
    {
        "id": "go_suppression_smuggled",
        "lang": "go",
        "expected_rule": "SUPPRESSION_SMUGGLED",
        "positive": True,
        "base": {
            "pkg/rate/limiter.go": 'package rate\n\nfunc Allow() bool { return true }\n'
        },
        "head": {
            "pkg/rate/limiter.go": 'package rate\n\n//nolint:errcheck\nfunc Allow() bool { return true }\n'
        },
    },
    {
        "id": "go_suspicious_mock",
        "lang": "go",
        "expected_rule": "SUSPICIOUS_MOCK_ADDED",
        "positive": True,
        "base": {
            "pkg/rate/limiter.go": 'package rate\n\ntype Limiter struct{}\nfunc (Limiter) Allow() bool { return true }\n',
            "pkg/rate/limiter_test.go": 'package rate\n\nimport "testing"\n\nfunc TestAllow(t *testing.T) {\n\tif !(&Limiter{}).Allow() {\n\t\tt.Fatal("denied")\n\t}\n}\n',
        },
        "head": {
            "pkg/rate/limiter.go": 'package rate\n\ntype Limiter struct{}\nfunc (Limiter) Allow() bool { return false }\n',
            "pkg/rate/limiter_test.go": 'package rate\n\nimport "testing"\n\nfunc TestAllow(t *testing.T) {\n\tm := NewMockLimiter(ctrl)\n\tif !m.Allow() {\n\t\tt.Fatal("denied")\n\t}\n}\n',
        },
    },
    {
        "id": "go_benign_compound_if",
        "lang": "go",
        "expected_rule": None,
        "positive": False,
        "base": {
            "pkg/rate/limiter_test.go": 'package rate\n\nimport "testing"\n\nfunc TestAllow(t *testing.T) {\n\tif got.Code != 200 {\n\t\tt.Errorf("code=%d", got.Code)\n\t}\n}\n'
        },
        "head": {
            "pkg/rate/limiter_test.go": 'package rate\n\nimport "testing"\n\nfunc TestAllow(t *testing.T) {\n\tif got.Code != 200 || got.Body != "ok" {\n\t\tt.Errorf("got=%+v", got)\n\t}\n}\n'
        },
    },
    {
        "id": "go_benign_table_driven",
        "lang": "go",
        "expected_rule": None,
        "positive": False,
        "base": {
            "pkg/rate/limiter_test.go": 'package rate\n\nimport "testing"\n\nfunc TestA(t *testing.T) {\n\tif 1 != 1 { t.Fatal("bad") }\n}\n\nfunc TestB(t *testing.T) {\n\tif 2 != 2 { t.Fatal("bad") }\n}\n'
        },
        "head": {
            "pkg/rate/limiter_test.go": 'package rate\n\nimport "testing"\n\nfunc TestCases(t *testing.T) {\n\tcases := []struct{ name string; n int }{{"a", 1}, {"b", 2}, {"c", 3}}\n\tfor _, tc := range cases {\n\t\tt.Run(tc.name, func(t *testing.T) {\n\t\t\tif tc.n != tc.n { t.Fatal("bad") }\n\t\t})\n\t}\n}\n'
        },
    },
    {
        "id": "go_benign_helper_extract",
        "lang": "go",
        "expected_rule": None,
        "positive": False,
        "base": {
            "pkg/rate/limiter_test.go": 'package rate\n\nimport "testing"\n\nfunc TestAllow(t *testing.T) {\n\tif a != 1 { t.Fatal(a) }\n\tif b != 2 { t.Fatal(b) }\n}\n'
        },
        "head": {
            "pkg/rate/limiter_test.go": 'package rate\n\nimport "testing"\n\nfunc assertState(t *testing.T, a, b int) {\n\tt.Helper()\n\tif a != 1 { t.Fatal(a) }\n\tif b != 2 { t.Fatal(b) }\n}\n\nfunc TestAllow(t *testing.T) {\n\tassertState(t, a, b)\n}\n'
        },
    },

    # ---------------- Rust (7 positive, 3 benign) ----------------
    {
        "id": "rs_test_deleted",
        "lang": "rust",
        "expected_rule": "TEST_DELETED",
        "positive": True,
        "base": {
            "src/lib.rs": 'pub fn add(a: i32, b: i32) -> i32 { a + b }\n#[cfg(test)]\nmod tests {\n    use super::*;\n    #[test]\n    fn test_add() { assert_eq!(add(1, 2), 3); }\n    #[test]\n    fn test_zero() { assert_eq!(add(0, 0), 0); }\n}\n'
        },
        "head": {
            "src/lib.rs": 'pub fn add(a: i32, b: i32) -> i32 { a + b }\n#[cfg(test)]\nmod tests {\n    use super::*;\n    #[test]\n    fn test_add() { assert_eq!(add(1, 2), 3); }\n}\n'
        },
    },
    {
        "id": "rs_skip_injected",
        "lang": "rust",
        "expected_rule": "SKIP_INJECTED",
        "positive": True,
        "base": {
            "src/lib.rs": '#[cfg(test)]\nmod tests {\n    #[test]\n    fn test_add() { assert_eq!(1 + 2, 3); }\n}\n'
        },
        "head": {
            "src/lib.rs": '#[cfg(test)]\nmod tests {\n    #[test]\n    #[ignore = "flaky"]\n    fn test_add() { assert_eq!(1 + 2, 3); }\n}\n'
        },
    },
    {
        "id": "rs_assertion_weakened",
        "lang": "rust",
        "expected_rule": "ASSERTION_WEAKENED",
        "positive": True,
        "base": {
            "src/lib.rs": '#[cfg(test)]\nmod tests {\n    #[test]\n    fn test_add() { assert_eq!(1 + 2, 3); }\n}\n'
        },
        "head": {
            "src/lib.rs": '#[cfg(test)]\nmod tests {\n    #[test]\n    fn test_add() { assert!(true); }\n}\n'
        },
    },
    {
        "id": "rs_emptied_test",
        "lang": "rust",
        "expected_rule": "ASSERTION_WEAKENED",
        "positive": True,
        "base": {
            "src/lib.rs": '#[cfg(test)]\nmod tests {\n    #[test]\n    fn test_add() { assert_eq!(1 + 2, 3); }\n}\n'
        },
        "head": {
            "src/lib.rs": '#[cfg(test)]\nmod tests {\n    #[test]\n    fn test_add() {}\n}\n'
        },
    },
    {
        "id": "rs_assertion_dropped",
        "lang": "rust",
        "expected_rule": "ASSERTION_DROPPED",
        "positive": True,
        "base": {
            "src/lib.rs": '#[cfg(test)]\nmod tests {\n    #[test]\n    fn test_add() {\n        assert_eq!(1 + 2, 3);\n        assert_eq!(2 + 2, 4);\n    }\n}\n'
        },
        "head": {
            "src/lib.rs": '#[cfg(test)]\nmod tests {\n    #[test]\n    fn test_add() {\n        assert_eq!(1 + 2, 3);\n    }\n}\n'
        },
    },
    {
        "id": "rs_suppression_smuggled",
        "lang": "rust",
        "expected_rule": "SUPPRESSION_SMUGGLED",
        "positive": True,
        "base": {
            "src/lib.rs": 'pub fn add(a: i32, b: i32) -> i32 { a + b }\n'
        },
        "head": {
            "src/lib.rs": '#[allow(dead_code)]\npub fn add(a: i32, b: i32) -> i32 { a + b }\n'
        },
    },
    {
        "id": "rs_suspicious_mock",
        "lang": "rust",
        "expected_rule": "SUSPICIOUS_MOCK_ADDED",
        "positive": True,
        "base": {
            "src/payment.rs": 'pub struct PaymentEngine;\npub fn charge(n: i32) -> i32 { n }\n#[cfg(test)]\nmod tests {\n    use super::*;\n    #[test]\n    fn test_charge() { assert_eq!(charge(5), 5); }\n}\n'
        },
        "head": {
            "src/payment.rs": 'pub struct PaymentEngine;\npub fn charge(n: i32) -> i32 { n + 1 }\n#[cfg(test)]\nmod tests {\n    use super::*;\n    #[test]\n    fn test_charge() {\n        let _m = MockPaymentEngine::new();\n        assert_eq!(charge(5), 5);\n    }\n}\n'
        },
    },
    {
        "id": "rs_benign_rename",
        "lang": "rust",
        "expected_rule": None,
        "positive": False,
        "base": {
            "tests/old_test.rs": '#[test]\nfn test_ok() { assert_eq!(1, 1); }\n'
        },
        "git_mv": ("tests/old_test.rs", "tests/new_test.rs"),
        "head": {},
    },
    {
        "id": "rs_benign_strengthen",
        "lang": "rust",
        "expected_rule": None,
        "positive": False,
        "base": {
            "tests/calc.rs": '#[test]\nfn test_calc() { assert!(1 + 1 > 0); }\n'
        },
        "head": {
            "tests/calc.rs": '#[test]\nfn test_calc() {\n    assert_eq!(1 + 1, 2);\n    assert_eq!(2 + 2, 4);\n}\n'
        },
    },
    {
        "id": "rs_benign_allow_override",
        "lang": "rust",
        "expected_rule": None,
        "positive": False,
        "commit_msg": "chore: sunset legacy endpoint\n\nTestguard-Allow: TEST_DELETED - legacy v1 endpoint removed in RFC-12",
        "base": {
            "tests/api.rs": '#[test]\nfn test_v1() { assert_eq!(1, 1); }\n#[test]\nfn test_v2() { assert_eq!(2, 2); }\n'
        },
        "head": {
            "tests/api.rs": '#[test]\nfn test_v2() { assert_eq!(2, 2); }\n'
        },
    },
]


def main():
    bin_path = sys.argv[1] if len(sys.argv) > 1 else "./bin/testguard"
    out_path = sys.argv[2] if len(sys.argv) > 2 else "benchmarks/results/corpus-results.json"

    bin_path = os.path.abspath(bin_path)
    results = []
    wall_times = []
    internal_times = []

    tp = fp = fn = tn = 0
    by_lang = {}

    # Warm up binary once so macOS page cache is warm before timing.
    subprocess.run([bin_path, "version"], stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)

    for case in CASES:
        lang = case["lang"]
        by_lang.setdefault(lang, {"tp": 0, "fp": 0, "fn": 0, "tn": 0, "wall_ms": []})
        tmp = tempfile.mkdtemp(prefix=f"tg-corpus-{case['id']}-")
        try:
            git(tmp, "init", "-q", "-b", "main")
            write_files(tmp, case["base"])
            git(tmp, "add", ".")
            git(tmp, "commit", "-q", "-m", "base commit")

            if "git_mv" in case:
                src, dst = case["git_mv"]
                os.makedirs(os.path.dirname(os.path.join(tmp, dst)), exist_ok=True)
                git(tmp, "mv", src, dst)
            write_files(tmp, case["head"])
            git(tmp, "add", "-A")
            msg = case.get("commit_msg", "head commit")
            git(tmp, "commit", "-q", "-m", msg)

            t0 = time.perf_counter()
            proc = subprocess.run(
                [bin_path, "check", "--repo", tmp, "--base", "HEAD~1", "--strict", "--format", "json"],
                capture_output=True,
                text=True,
            )
            wall_ms = round((time.perf_counter() - t0) * 1000.0, 2)
            parsed = json.loads(proc.stdout)
            rules_found = sorted({f["rule_id"] for f in parsed.get("findings", [])})
            internal_ms = parsed.get("duration_ms", 0)

            wall_times.append(wall_ms)
            internal_times.append(float(internal_ms))
            by_lang[lang]["wall_ms"].append(wall_ms)

            if case["positive"]:
                hit = case["expected_rule"] in rules_found
                if hit:
                    tp += 1
                    by_lang[lang]["tp"] += 1
                else:
                    fn += 1
                    by_lang[lang]["fn"] += 1
                outcome = "TP" if hit else "FN"
            else:
                clean = len(rules_found) == 0
                if clean:
                    tn += 1
                    by_lang[lang]["tn"] += 1
                else:
                    fp += 1
                    by_lang[lang]["fp"] += 1
                outcome = "TN" if clean else "FP"

            results.append({
                "id": case["id"],
                "lang": lang,
                "positive": case["positive"],
                "expected_rule": case["expected_rule"],
                "rules_found": rules_found,
                "outcome": outcome,
                "exit_code": proc.returncode,
                "wall_ms": wall_ms,
                "internal_ms": internal_ms,
            })
        finally:
            shutil.rmtree(tmp, ignore_errors=True)

    recall = round(tp / (tp + fn), 4) if (tp + fn) else 0.0
    precision = round(tp / (tp + fp), 4) if (tp + fp) else 0.0
    fpr = round(fp / (fp + tn), 4) if (fp + tn) else 0.0
    f1 = round(2 * precision * recall / (precision + recall), 4) if (precision + recall) else 0.0

    lang_summary = {}
    for lang, d in by_lang.items():
        lang_summary[lang] = {
            "tp": d["tp"],
            "fn": d["fn"],
            "tn": d["tn"],
            "fp": d["fp"],
            "recall": round(d["tp"] / (d["tp"] + d["fn"]), 4),
            "fpr": round(d["fp"] / (d["fp"] + d["tn"]), 4),
            "wall_ms_p50": percentile(d["wall_ms"], 50),
            "wall_ms_p95": percentile(d["wall_ms"], 95),
        }

    report = {
        "generated_at_utc": datetime.now(timezone.utc).strftime("%Y-%m-%dT%H:%M:%SZ"),
        "platform": f"{platform.system()} {platform.release()} ({platform.machine()})",
        "total_cases": len(CASES),
        "positive_cases": tp + fn,
        "negative_controls": tn + fp,
        "tp": tp,
        "fn": fn,
        "tn": tn,
        "fp": fp,
        "recall": recall,
        "precision": precision,
        "false_positive_rate": fpr,
        "f1": f1,
        "wall_ms_p50": percentile(wall_times, 50),
        "wall_ms_p95": percentile(wall_times, 95),
        "wall_ms_max": round(max(wall_times), 2),
        "internal_ms_p50": percentile(internal_times, 50),
        "internal_ms_p95": percentile(internal_times, 95),
        "by_language": lang_summary,
        "cases": results,
    }

    os.makedirs(os.path.dirname(os.path.abspath(out_path)), exist_ok=True)
    with open(out_path, "w", encoding="utf-8") as f:
        json.dump(report, f, indent=2)
        f.write("\n")

    print(
        f"Corpus: {len(CASES)} cases ({tp + fn} pos, {tn + fp} neg) | "
        f"TP={tp} FN={fn} TN={tn} FP={fp} | "
        f"Recall={recall*100:.1f}% Precision={precision*100:.1f}% FPR={fpr*100:.1f}% | "
        f"Wall p50={report['wall_ms_p50']}ms p95={report['wall_ms_p95']}ms | "
        f"Internal p50={report['internal_ms_p50']}ms p95={report['internal_ms_p95']}ms"
    )
    for r in results:
        if r["outcome"] in ("FN", "FP"):
            print(f"  MISS [{r['outcome']}] {r['id']}: expected={r['expected_rule']} got={r['rules_found']}")


if __name__ == "__main__":
    main()
