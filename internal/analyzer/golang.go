package analyzer

import (
	"regexp"
	"strings"

	"github.com/odvcencio/gotreesitter"
)

var reGoMockNew = regexp.MustCompile(`^(?:.*\.)?NewMock([A-Za-z0-9_]+)$`)

func analyzeGo(root *gotreesitter.Node, src []byte, tsLang *gotreesitter.Language, snap *FileSnapshot) {
	if !snap.IsTestFile {
		extractGoProdSymbols(root, src, tsLang, snap)
		return
	}

	for i := 0; i < root.NamedChildCount(); i++ {
		child := root.NamedChild(i)
		if child.Type(tsLang) != "function_declaration" {
			continue
		}
		nameNode := child.ChildByFieldName("name", tsLang)
		bodyNode := child.ChildByFieldName("body", tsLang)
		if nameNode == nil || bodyNode == nil {
			continue
		}
		fnName := nameNode.Text(src)

		if isGoTestFunc(fnName, child, src, tsLang) {
			tc, mocks := extractGoTestFunc(fnName, child, bodyNode, src, tsLang)
			snap.Tests = append(snap.Tests, tc)
			snap.Mocks = append(snap.Mocks, mocks...)
		} else {
			assertions, _, mocks, _ := extractGoBodyInfo(bodyNode, src, tsLang)
			snap.Mocks = append(snap.Mocks, mocks...)
			if len(assertions) > 0 {
				snap.HelperFuncs = append(snap.HelperFuncs, HelperFunc{
					Name:           fnName,
					StartLine:      nodeLine(child),
					EndLine:        nodeEndLine(child),
					AssertionCount: len(assertions),
				})
			}
		}
	}
}

func extractGoProdSymbols(root *gotreesitter.Node, src []byte, tsLang *gotreesitter.Language, snap *FileSnapshot) {
	seen := map[string]bool{}
	addSym := func(s string) {
		s = strings.TrimSpace(s)
		if len(s) >= 2 && !seen[s] {
			seen[s] = true
			snap.ExportedSyms = append(snap.ExportedSyms, s)
		}
	}

	gotreesitter.Walk(root, func(node *gotreesitter.Node, _ int) gotreesitter.WalkAction {
		switch node.Type(tsLang) {
		case "function_declaration", "method_declaration":
			if nameNode := node.ChildByFieldName("name", tsLang); nameNode != nil {
				addSym(nameNode.Text(src))
			}
		case "type_spec":
			if nameNode := node.ChildByFieldName("name", tsLang); nameNode != nil {
				addSym(nameNode.Text(src))
			}
		}
		return gotreesitter.WalkContinue
	})
}

func isGoTestFunc(name string, fn *gotreesitter.Node, src []byte, tsLang *gotreesitter.Language) bool {
	if !(strings.HasPrefix(name, "Test") || strings.HasPrefix(name, "Benchmark") || strings.HasPrefix(name, "Fuzz")) {
		return false
	}
	if name == "TestMain" {
		return false
	}
	params := fn.ChildByFieldName("parameters", tsLang)
	if params == nil {
		return false
	}
	pt := params.Text(src)
	return strings.Contains(pt, "testing.T") || strings.Contains(pt, "testing.B") || strings.Contains(pt, "testing.F")
}

func extractGoTestFunc(name string, fn, body *gotreesitter.Node, src []byte, tsLang *gotreesitter.Language) (TestCase, []MockCall) {
	assertions, skips, mocks, helpers := extractGoBodyInfo(body, src, tsLang)
	paramCount, isParam := detectGoTableDrivenCases(body, src, tsLang)

	return TestCase{
		Name:            name,
		SimpleName:      name,
		StartLine:       nodeLine(fn),
		EndLine:         nodeEndLine(fn),
		Language:        LangGo,
		Skipped:         len(skips) > 0,
		SkipMarkers:     skips,
		ParamCount:      paramCount,
		IsParameterized: isParam,
		RawBody:         body.Text(src),
		Assertions:      assertions,
		CalledHelpers:   helpers,
		BodyEmpty:       isGoBlockEmpty(body, tsLang),
	}, mocks
}

func detectGoTableDrivenCases(body *gotreesitter.Node, src []byte, tsLang *gotreesitter.Language) (int, bool) {
	// Detect either:
	// 1. Table-driven slice/map literal (e.g. cases := []struct{...}{ {...}, {...} }) combined with t.Run or for-range
	// 2. Multiple static t.Run("case", func(t *testing.T){...}) calls.
	tRunCalls := 0
	hasForRange := false
	maxTableEntries := 0

	gotreesitter.Walk(body, func(node *gotreesitter.Node, _ int) gotreesitter.WalkAction {
		nt := node.Type(tsLang)
		switch nt {
		case "for_statement":
			if strings.Contains(node.Text(src), "range") {
				hasForRange = true
			}
		case "call_expression":
			fn := node.ChildByFieldName("function", tsLang)
			if fn != nil && fn.Type(tsLang) == "selector_expression" {
				field := fn.ChildByFieldName("field", tsLang)
				if field != nil && field.Text(src) == "Run" {
					tRunCalls++
				}
			}
		case "composite_literal":
			typeNode := node.ChildByFieldName("type", tsLang)
			litBody := node.ChildByFieldName("body", tsLang)
			if typeNode != nil && litBody != nil {
				tt := typeNode.Type(tsLang)
				if tt == "slice_type" || tt == "array_type" || tt == "map_type" {
					// Count top-level elements inside literal_value
					entries := 0
					for i := 0; i < litBody.NamedChildCount(); i++ {
						et := litBody.NamedChild(i).Type(tsLang)
						if et == "literal_element" || et == "keyed_element" {
							entries++
						}
					}
					if entries > maxTableEntries {
						maxTableEntries = entries
					}
				}
			}
		}
		return gotreesitter.WalkContinue
	})

	if maxTableEntries >= 2 && (tRunCalls > 0 || hasForRange) {
		return maxTableEntries, true
	}
	if tRunCalls >= 2 {
		return tRunCalls, true
	}
	return 0, false
}

func isGoBlockEmpty(body *gotreesitter.Node, tsLang *gotreesitter.Language) bool {
	for i := 0; i < body.NamedChildCount(); i++ {
		nt := body.NamedChild(i).Type(tsLang)
		if nt != "comment" && nt != "empty_statement" {
			return false
		}
	}
	return true
}

func extractGoBodyInfo(body *gotreesitter.Node, src []byte, tsLang *gotreesitter.Language) ([]Assertion, []SkipMarker, []MockCall, []string) {
	var (
		assertions []Assertion
		skips      []SkipMarker
		mocks      []MockCall
		helpers    []string
		seenHelper = map[string]bool{}
	)

	gotreesitter.Walk(body, func(node *gotreesitter.Node, _ int) gotreesitter.WalkAction {
		nt := node.Type(tsLang)
		switch nt {
		case "if_statement":
			// Inspect standard Go testing idiom: if <cond> { t.Errorf(...) / t.Fatalf(...) }
			cond := node.ChildByFieldName("condition", tsLang)
			cons := node.ChildByFieldName("consequence", tsLang)
			if cond != nil && cons != nil && goBlockCallsTestingFail(cons, src, tsLang) {
				kind, tier := classifyGoIfCondition(cond, src, tsLang)
				assertions = append(assertions, Assertion{
					Kind: kind,
					Tier: tier,
					Line: nodeLine(node),
					Text: compactSnippet(node.Text(src)),
				})
				// Do not double-count the t.Errorf inside cons, but still check skips/mocks inside cons.
				return gotreesitter.WalkSkipChildren
			}

		case "call_expression":
			fn := node.ChildByFieldName("function", tsLang)
			if fn == nil {
				return gotreesitter.WalkContinue
			}
			callee := normalizeGoCallee(fn.Text(src))

			// Check t.Skip / t.SkipNow / t.Skipf
			if fn.Type(tsLang) == "selector_expression" {
				field := fn.ChildByFieldName("field", tsLang)
				operand := fn.ChildByFieldName("operand", tsLang)
				if field != nil && operand != nil {
					method := field.Text(src)
					recv := operand.Text(src)

					if (method == "Skip" || method == "SkipNow" || method == "Skipf") && isGoTestingReceiver(recv) {
						skips = append(skips, SkipMarker{
							Kind: "skip",
							Text: compactSnippet(node.Text(src)),
							Line: nodeLine(node),
						})
						return gotreesitter.WalkSkipChildren
					}

					// Testify assert.* / require.*
					if recv == "assert" || recv == "require" || strings.HasSuffix(recv, ".assert") || strings.HasSuffix(recv, ".require") {
						if tier := classifyGoTestifyMethod(method, node, src, tsLang); tier > 0 {
							assertions = append(assertions, Assertion{
								Kind: recv + "." + method,
								Tier: tier,
								Line: nodeLine(node),
								Text: compactSnippet(node.Text(src)),
							})
							return gotreesitter.WalkSkipChildren
						}
					}

					// Direct t.Error / t.Fatal outside an if_statement
					if isGoTestingFailMethod(method) && isGoTestingReceiver(recv) {
						assertions = append(assertions, Assertion{
							Kind: recv + "." + method,
							Tier: TierModerate,
							Line: nodeLine(node),
							Text: compactSnippet(node.Text(src)),
						})
						return gotreesitter.WalkSkipChildren
					}
				}
			}

			// Mock calls: NewMock<Name>(ctrl), gomonkey.ApplyFunc, monkey.Patch
			if m, ok := parseGoMockCall(callee, node, src, tsLang); ok {
				mocks = append(mocks, m)
			}

			// Local helper call
			if fn.Type(tsLang) == "identifier" {
				name := fn.Text(src)
				if !seenHelper[name] {
					seenHelper[name] = true
					helpers = append(helpers, name)
				}
			}
		}
		return gotreesitter.WalkContinue
	})

	return assertions, skips, mocks, helpers
}

func normalizeGoCallee(s string) string {
	return strings.Join(strings.Fields(strings.TrimSpace(s)), "")
}

func isGoTestingReceiver(recv string) bool {
	switch recv {
	case "t", "b", "f", "tb", "tt":
		return true
	}
	return false
}

func isGoTestingFailMethod(method string) bool {
	switch method {
	case "Error", "Errorf", "Fatal", "Fatalf", "Fail", "FailNow":
		return true
	}
	return false
}

func goBlockCallsTestingFail(block *gotreesitter.Node, src []byte, tsLang *gotreesitter.Language) bool {
	found := false
	gotreesitter.Walk(block, func(n *gotreesitter.Node, _ int) gotreesitter.WalkAction {
		if n.Type(tsLang) == "call_expression" {
			fn := n.ChildByFieldName("function", tsLang)
			if fn != nil && fn.Type(tsLang) == "selector_expression" {
				field := fn.ChildByFieldName("field", tsLang)
				if field != nil && isGoTestingFailMethod(field.Text(src)) {
					found = true
					return gotreesitter.WalkStop
				}
			}
		}
		return gotreesitter.WalkContinue
	})
	return found
}

func classifyGoIfCondition(cond *gotreesitter.Node, src []byte, tsLang *gotreesitter.Language) (string, AssertionTier) {
	for cond != nil && cond.Type(tsLang) == "parenthesized_expression" && cond.NamedChildCount() == 1 {
		cond = cond.NamedChild(0)
	}
	if cond == nil {
		return "if check", TierWeak
	}
	txt := strings.TrimSpace(cond.Text(src))
	if strings.Contains(txt, "reflect.DeepEqual") || strings.Contains(txt, "cmp.Equal") ||
		strings.Contains(txt, "cmp.Diff") || strings.Contains(txt, "bytes.Equal") ||
		strings.Contains(txt, "slices.Equal") || strings.Contains(txt, "maps.Equal") {
		return "reflect.DeepEqual", TierStrong
	}
	if strings.Contains(txt, "strings.Contains") || strings.Contains(txt, "errors.Is") || strings.Contains(txt, "errors.As") {
		return "strings.Contains", TierModerate
	}

	if cond.Type(tsLang) == "binary_expression" {
		opNode := cond.ChildByFieldName("operator", tsLang)
		left := cond.ChildByFieldName("left", tsLang)
		right := cond.ChildByFieldName("right", tsLang)
		if opNode != nil && left != nil && right != nil {
			op := opNode.Text(src)
			// Compound conditions (e.g. `if got.A != want.A || got.B != want.B`) inherit the strongest clause.
			if op == "||" || op == "&&" {
				lKind, lTier := classifyGoIfCondition(left, src, tsLang)
				rKind, rTier := classifyGoIfCondition(right, src, tsLang)
				if rTier > lTier {
					return rKind, rTier
				}
				return lKind, lTier
			}
			lt := strings.TrimSpace(left.Text(src))
			rt := strings.TrimSpace(right.Text(src))
			// `if err != nil { t.Fatal(err) }` or `if got == nil`
			if lt == "nil" || rt == "nil" {
				return "if " + op + " nil", TierModerate
			}
			// `if got != want { t.Errorf(...) }` -> exact equality assertion!
			if op == "!=" || op == "==" {
				if lt == rt {
					return "if tautology", TierWeak
				}
				return "if " + op, TierStrong
			}
			if op == "<" || op == "<=" || op == ">" || op == ">=" {
				return "if " + op, TierModerate
			}
		}
	}

	if txt == "false" || txt == "!true" {
		return "if false", TierWeak
	}
	return "if check", TierWeak
}

func classifyGoTestifyMethod(method string, call *gotreesitter.Node, src []byte, tsLang *gotreesitter.Language) AssertionTier {
	switch method {
	case "Equal", "Exactly", "EqualValues", "EqualExportedValues",
		"JSONEq", "YAMLEq", "ElementsMatch", "Same", "InDelta", "InEpsilon",
		"ErrorIs", "ErrorAs":
		return TierStrong
	case "NotEqual", "NotEqualValues", "Contains", "NotContains",
		"Error", "NoError", "EqualError", "ErrorContains",
		"Len", "Greater", "GreaterOrEqual", "Less", "LessOrEqual",
		"Regexp", "NotRegexp", "Panics", "NotPanics",
		"IsType", "Implements", "Subset", "Empty", "NotEmpty",
		"Zero", "NotZero", "Nil":
		return TierModerate
	case "True", "False", "NotNil", "Condition":
		return TierWeak
	}
	return 0
}

func parseGoMockCall(callee string, call *gotreesitter.Node, src []byte, tsLang *gotreesitter.Language) (MockCall, bool) {
	if m := reGoMockNew.FindStringSubmatch(callee); len(m) == 2 {
		return MockCall{
			Kind:   "gomock",
			Target: m[1],
			Line:   nodeLine(call),
			Text:   compactSnippet(call.Text(src)),
		}, true
	}
	if strings.Contains(callee, "gomonkey.ApplyFunc") || strings.Contains(callee, "gomonkey.ApplyMethod") || strings.Contains(callee, "monkey.Patch") {
		args := call.ChildByFieldName("arguments", tsLang)
		target := ""
		if args != nil && args.NamedChildCount() > 0 {
			target = strings.TrimSpace(args.NamedChild(0).Text(src))
		}
		if target != "" {
			return MockCall{
				Kind:   callee,
				Target: target,
				Line:   nodeLine(call),
				Text:   compactSnippet(call.Text(src)),
			}, true
		}
	}
	return MockCall{}, false
}
