package analyzer

import (
	"strings"

	"github.com/odvcencio/gotreesitter"
)

func analyzePython(root *gotreesitter.Node, src []byte, tsLang *gotreesitter.Language, snap *FileSnapshot) {
	if !snap.IsTestFile {
		extractPythonProdSymbols(root, src, tsLang, snap)
		return
	}

	walkPythonTopLevel(root, src, tsLang, snap, "", nil, 0)
	extractPythonTopLevelMocks(root, src, tsLang, snap)
}

func extractPythonProdSymbols(root *gotreesitter.Node, src []byte, tsLang *gotreesitter.Language, snap *FileSnapshot) {
	seen := map[string]bool{}
	addSym := func(s string) {
		s = strings.TrimSpace(s)
		if len(s) >= 2 && !strings.HasPrefix(s, "__") && !seen[s] {
			seen[s] = true
			snap.ExportedSyms = append(snap.ExportedSyms, s)
		}
	}

	gotreesitter.Walk(root, func(node *gotreesitter.Node, _ int) gotreesitter.WalkAction {
		nt := node.Type(tsLang)
		switch nt {
		case "function_definition", "class_definition":
			if nameNode := node.ChildByFieldName("name", tsLang); nameNode != nil {
				addSym(nameNode.Text(src))
			}
		}
		return gotreesitter.WalkContinue
	})
}

func walkPythonTopLevel(container *gotreesitter.Node, src []byte, tsLang *gotreesitter.Language, snap *FileSnapshot, className string, classSkips []SkipMarker, classParams int) {
	for i := 0; i < container.NamedChildCount(); i++ {
		child := container.NamedChild(i)
		nt := child.Type(tsLang)

		var decorators []*gotreesitter.Node
		defNode := child
		if nt == "decorated_definition" {
			for j := 0; j < child.NamedChildCount(); j++ {
				sub := child.NamedChild(j)
				subType := sub.Type(tsLang)
				if subType == "decorator" {
					decorators = append(decorators, sub)
				} else if subType == "function_definition" || subType == "class_definition" {
					defNode = sub
				}
			}
			nt = defNode.Type(tsLang)
		}

		switch nt {
		case "class_definition":
			nameNode := defNode.ChildByFieldName("name", tsLang)
			bodyNode := defNode.ChildByFieldName("body", tsLang)
			if nameNode == nil || bodyNode == nil {
				continue
			}
			cls := nameNode.Text(src)
			isTestClass := strings.HasPrefix(cls, "Test") || strings.HasSuffix(cls, "Test") || strings.HasSuffix(cls, "Tests") || inheritsUnitTest(defNode, src, tsLang)
			if !isTestClass {
				continue
			}
			skips, pCount, decMocks := parsePythonDecorators(decorators, src, tsLang)
			snap.Mocks = append(snap.Mocks, decMocks...)
			combinedSkips := append(append([]SkipMarker(nil), classSkips...), skips...)
			combinedParams := classParams
			if pCount > 0 {
				if combinedParams > 0 {
					combinedParams *= pCount
				} else {
					combinedParams = pCount
				}
			}
			walkPythonTopLevel(bodyNode, src, tsLang, snap, cls, combinedSkips, combinedParams)

		case "function_definition":
			nameNode := defNode.ChildByFieldName("name", tsLang)
			bodyNode := defNode.ChildByFieldName("body", tsLang)
			if nameNode == nil || bodyNode == nil {
				continue
			}
			fnName := nameNode.Text(src)
			skips, pCount, decMocks := parsePythonDecorators(decorators, src, tsLang)
			snap.Mocks = append(snap.Mocks, decMocks...)

			if strings.HasPrefix(fnName, "test_") || fnName == "test" {
				allSkips := append(append([]SkipMarker(nil), classSkips...), skips...)
				assertions, swallowed, bodySkips, bodyMocks, calledHelpers, subTestCount := extractPythonBodyInfo(bodyNode, src, tsLang)
				allSkips = append(allSkips, bodySkips...)
				snap.Mocks = append(snap.Mocks, bodyMocks...)

				totalParams := pCount
				if classParams > 0 {
					if totalParams > 0 {
						totalParams *= classParams
					} else {
						totalParams = classParams
					}
				}
				if subTestCount > totalParams {
					totalParams = subTestCount
				}

				fullName := fnName
				if className != "" {
					fullName = className + "." + fnName
				}

				startNode := defNode
				if len(decorators) > 0 {
					startNode = child
				}

				snap.Tests = append(snap.Tests, TestCase{
					Name:            fullName,
					SimpleName:      fnName,
					StartLine:       nodeLine(startNode),
					EndLine:         nodeEndLine(defNode),
					Language:        LangPython,
					Skipped:         len(allSkips) > 0,
					SkipMarkers:     allSkips,
					ParamCount:      totalParams,
					IsParameterized: totalParams > 0,
					RawBody:         bodyNode.Text(src),
					Assertions:      assertions,
					SwallowedErrors: swallowed,
					CalledHelpers:   calledHelpers,
					BodyEmpty:       isPythonBlockEmpty(bodyNode, src, tsLang),
				})
			} else {
				// Non-test helper function in test file
				assertions, _, _, bodyMocks, _, _ := extractPythonBodyInfo(bodyNode, src, tsLang)
				snap.Mocks = append(snap.Mocks, bodyMocks...)
				if len(assertions) > 0 {
					snap.HelperFuncs = append(snap.HelperFuncs, HelperFunc{
						Name:           fnName,
						StartLine:      nodeLine(defNode),
						EndLine:        nodeEndLine(defNode),
						AssertionCount: len(assertions),
					})
				}
			}
		}
	}
}

func inheritsUnitTest(classNode *gotreesitter.Node, src []byte, tsLang *gotreesitter.Language) bool {
	supers := classNode.ChildByFieldName("superclasses", tsLang)
	if supers == nil {
		return false
	}
	text := supers.Text(src)
	return strings.Contains(text, "TestCase")
}

func parsePythonDecorators(decorators []*gotreesitter.Node, src []byte, tsLang *gotreesitter.Language) ([]SkipMarker, int, []MockCall) {
	var (
		skips      []SkipMarker
		paramCount int
		mocks      []MockCall
	)
	for _, dec := range decorators {
		text := strings.TrimSpace(dec.Text(src))
		line := nodeLine(dec)
		lower := strings.ToLower(text)

		// Skip / xfail decorators
		switch {
		case strings.Contains(lower, "mark.skipif") || strings.Contains(lower, "unittest.skipif") || strings.Contains(lower, "unittest.skipunless") ||
			strings.Contains(lower, "mark.skip") || strings.Contains(lower, "unittest.skip") ||
			strings.HasPrefix(lower, "@skip(") || lower == "@skip":
			skips = append(skips, SkipMarker{Kind: "skip", Text: compactSnippet(text), Line: line})
		case strings.Contains(lower, "mark.xfail") || strings.Contains(lower, "expectedfailure") ||
			strings.HasPrefix(lower, "@xfail(") || lower == "@xfail":
			skips = append(skips, SkipMarker{Kind: "xfail", Text: compactSnippet(text), Line: line})
		}

		// Parametrize decorator
		if strings.Contains(lower, "parametrize") {
			cnt := countPythonParametrizeValues(dec, src, tsLang)
			if cnt <= 0 {
				cnt = 1
			}
			if paramCount == 0 {
				paramCount = cnt
			} else {
				paramCount *= cnt
			}
		}

		// @patch / @mock.patch / @unittest.mock.patch / @patch.object
		if m, ok := parsePythonPatchDecorator(dec, src, tsLang); ok {
			mocks = append(mocks, m)
		}
	}
	return skips, paramCount, mocks
}

func countPythonParametrizeValues(dec *gotreesitter.Node, src []byte, tsLang *gotreesitter.Language) int {
	count := 0
	gotreesitter.Walk(dec, func(n *gotreesitter.Node, _ int) gotreesitter.WalkAction {
		if n.Type(tsLang) == "call" {
			args := n.ChildByFieldName("arguments", tsLang)
			if args == nil {
				return gotreesitter.WalkStop
			}
			var valuesNode *gotreesitter.Node
			positional := 0
			for i := 0; i < args.NamedChildCount(); i++ {
				arg := args.NamedChild(i)
				if arg.Type(tsLang) == "keyword_argument" {
					k := arg.ChildByFieldName("name", tsLang)
					v := arg.ChildByFieldName("value", tsLang)
					if k != nil && k.Text(src) == "argvalues" && v != nil {
						valuesNode = v
						break
					}
				} else {
					positional++
					if positional == 2 {
						valuesNode = arg
						break
					}
				}
			}
			if valuesNode != nil {
				vt := valuesNode.Type(tsLang)
				if vt == "list" || vt == "tuple" || vt == "set" {
					count = valuesNode.NamedChildCount()
				}
			}
			return gotreesitter.WalkStop
		}
		return gotreesitter.WalkContinue
	})
	return count
}

func parsePythonPatchDecorator(dec *gotreesitter.Node, src []byte, tsLang *gotreesitter.Language) (MockCall, bool) {
	var callNode *gotreesitter.Node
	gotreesitter.Walk(dec, func(n *gotreesitter.Node, _ int) gotreesitter.WalkAction {
		if n.Type(tsLang) == "call" {
			callNode = n
			return gotreesitter.WalkStop
		}
		return gotreesitter.WalkContinue
	})
	if callNode == nil {
		return MockCall{}, false
	}
	return parsePythonMockCall(callNode, src, tsLang, true)
}

func extractPythonTopLevelMocks(root *gotreesitter.Node, src []byte, tsLang *gotreesitter.Language, snap *FileSnapshot) {
	// Capture module-level patch calls outside functions/classes.
	for i := 0; i < root.NamedChildCount(); i++ {
		ch := root.NamedChild(i)
		nt := ch.Type(tsLang)
		if nt == "function_definition" || nt == "class_definition" || nt == "decorated_definition" {
			continue
		}
		gotreesitter.Walk(ch, func(n *gotreesitter.Node, _ int) gotreesitter.WalkAction {
			if n.Type(tsLang) == "call" {
				if m, ok := parsePythonMockCall(n, src, tsLang, false); ok {
					snap.Mocks = append(snap.Mocks, m)
				}
			}
			return gotreesitter.WalkContinue
		})
	}
}

func extractPythonBodyInfo(body *gotreesitter.Node, src []byte, tsLang *gotreesitter.Language) ([]Assertion, []SwallowedError, []SkipMarker, []MockCall, []string, int) {
	var (
		assertions   []Assertion
		swallowed    []SwallowedError
		skips        []SkipMarker
		mocks        []MockCall
		helpers      []string
		seenHelper   = map[string]bool{}
		subTestCount int
	)

	gotreesitter.Walk(body, func(node *gotreesitter.Node, _ int) gotreesitter.WalkAction {
		nt := node.Type(tsLang)
		switch nt {
		case "assert_statement":
			a := classifyPythonAssertStmt(node, src, tsLang)
			assertions = append(assertions, a)
			return gotreesitter.WalkSkipChildren

		case "except_clause":
			if isPythonExceptSwallowed(node, src, tsLang) {
				swallowed = append(swallowed, SwallowedError{
					Kind: "empty_except",
					Line: nodeLine(node),
					Text: compactSnippet(node.Text(src)),
				})
			}

		case "raise_statement":
			txt := node.Text(src)
			if strings.Contains(txt, "SkipTest") {
				skips = append(skips, SkipMarker{
					Kind: "skip",
					Text: compactSnippet(txt),
					Line: nodeLine(node),
				})
			}

		case "call":
			fn := node.ChildByFieldName("function", tsLang)
			if fn == nil {
				return gotreesitter.WalkContinue
			}
			callee := normalizePythonCallee(fn.Text(src))

			// Body skip calls
			switch callee {
			case "pytest.skip", "self.skipTest":
				skips = append(skips, SkipMarker{Kind: "skip", Text: compactSnippet(node.Text(src)), Line: nodeLine(node)})
				return gotreesitter.WalkSkipChildren
			case "pytest.xfail":
				skips = append(skips, SkipMarker{Kind: "xfail", Text: compactSnippet(node.Text(src)), Line: nodeLine(node)})
				return gotreesitter.WalkSkipChildren
			}

			// Mock / patch / monkeypatch calls
			if m, ok := parsePythonMockCall(node, src, tsLang, false); ok {
				mocks = append(mocks, m)
			}

			// unittest self.assert* / pytest.raises / mock.assert_*
			if a, ok := classifyPythonCallAssertion(callee, node, src, tsLang); ok {
				assertions = append(assertions, a)
				return gotreesitter.WalkSkipChildren
			}

			// self.subTest inside a for loop
			if callee == "self.subTest" {
				subTestCount += 2 // indicates subTest loop
			}

			// Local helper call
			if fn.Type(tsLang) == "identifier" {
				name := fn.Text(src)
				if !seenHelper[name] {
					seenHelper[name] = true
					helpers = append(helpers, name)
				}
			} else if strings.HasPrefix(callee, "self.") {
				method := strings.TrimPrefix(callee, "self.")
				if !strings.HasPrefix(method, "assert") && !seenHelper[method] {
					seenHelper[method] = true
					helpers = append(helpers, method)
				}
			}
		}
		return gotreesitter.WalkContinue
	})

	return assertions, swallowed, skips, mocks, helpers, subTestCount
}

func normalizePythonCallee(s string) string {
	return strings.Join(strings.Fields(strings.TrimSpace(s)), "")
}

func classifyPythonAssertStmt(stmt *gotreesitter.Node, src []byte, tsLang *gotreesitter.Language) Assertion {
	text := compactSnippet(stmt.Text(src))
	line := nodeLine(stmt)

	if stmt.NamedChildCount() == 0 {
		return Assertion{Kind: "assert", Tier: TierWeak, Line: line, Text: text}
	}
	cond := stmt.NamedChild(0)
	// Unwrap parenthesized expressions
	for cond != nil && cond.Type(tsLang) == "parenthesized_expression" && cond.NamedChildCount() > 0 {
		cond = cond.NamedChild(0)
	}
	if cond == nil {
		return Assertion{Kind: "assert", Tier: TierWeak, Line: line, Text: text}
	}

	switch cond.Type(tsLang) {
	case "true", "integer", "float", "string":
		return Assertion{Kind: "assert " + strings.TrimSpace(cond.Text(src)), Tier: TierWeak, Line: line, Text: text}

	case "comparison_operator":
		op, lhs, rhs := inspectPythonComparison(cond, src, tsLang)
		if lhs != "" && rhs != "" && lhs == rhs && (op == "==" || op == "is") {
			return Assertion{Kind: "assert tautology", Tier: TierWeak, Line: line, Text: text}
		}
		switch op {
		case "==":
			return Assertion{Kind: "assert ==", Tier: TierStrong, Line: line, Text: text}
		case "!=", "<", "<=", ">", ">=", "in", "not in", "is", "is not":
			return Assertion{Kind: "assert " + op, Tier: TierModerate, Line: line, Text: text}
		default:
			return Assertion{Kind: "assert comparison", Tier: TierModerate, Line: line, Text: text}
		}

	case "call":
		fn := cond.ChildByFieldName("function", tsLang)
		if fn != nil {
			fnName := fn.Text(src)
			if fnName == "isinstance" || fnName == "issubclass" || fnName == "hasattr" {
				return Assertion{Kind: "assert " + fnName, Tier: TierModerate, Line: line, Text: text}
			}
			if strings.HasSuffix(fnName, "isclose") || strings.HasSuffix(fnName, "approx") {
				return Assertion{Kind: "assert approx", Tier: TierStrong, Line: line, Text: text}
			}
		}
		return Assertion{Kind: "assert expr", Tier: TierWeak, Line: line, Text: text}

	case "not_operator":
		inner := ""
		if cond.NamedChildCount() > 0 {
			inner = strings.TrimSpace(cond.NamedChild(0).Text(src))
		}
		if inner == "False" || inner == "0" || inner == "None" {
			return Assertion{Kind: "assert not " + inner, Tier: TierWeak, Line: line, Text: text}
		}
		return Assertion{Kind: "assert not", Tier: TierWeak, Line: line, Text: text}

	case "boolean_operator":
		// e.g. assert a == 1 and b == 2 -> take highest tier among operands
		bestTier := TierWeak
		bestKind := "assert expr"
		gotreesitter.Walk(cond, func(n *gotreesitter.Node, _ int) gotreesitter.WalkAction {
			if n.Type(tsLang) == "comparison_operator" {
				op, lhs, rhs := inspectPythonComparison(n, src, tsLang)
				if op == "==" && lhs != rhs {
					bestTier = TierStrong
					bestKind = "assert =="
					return gotreesitter.WalkStop
				}
				if bestTier < TierModerate {
					bestTier = TierModerate
					bestKind = "assert " + op
				}
			}
			return gotreesitter.WalkContinue
		})
		return Assertion{Kind: bestKind, Tier: bestTier, Line: line, Text: text}

	default:
		// Bare `assert x` or `assert res.ok`
		return Assertion{Kind: "assert x", Tier: TierWeak, Line: line, Text: text}
	}
}

func inspectPythonComparison(comp *gotreesitter.Node, src []byte, tsLang *gotreesitter.Language) (op, lhs, rhs string) {
	if comp.NamedChildCount() >= 2 {
		lhs = strings.TrimSpace(comp.NamedChild(0).Text(src))
		rhs = strings.TrimSpace(comp.NamedChild(comp.NamedChildCount() - 1).Text(src))
	}
	for i := 0; i < comp.ChildCount(); i++ {
		ch := comp.Child(i)
		if !ch.IsNamed() {
			t := strings.TrimSpace(ch.Text(src))
			switch t {
			case "==", "!=", "<", "<=", ">", ">=", "in", "is":
				if op != "" {
					op = op + " " + t
				} else {
					op = t
				}
			case "not":
				if op != "" {
					op = op + " not"
				} else {
					op = "not"
				}
			}
		} else if ch.Type(tsLang) == "not in" || ch.Type(tsLang) == "is not" {
			op = ch.Type(tsLang)
		}
	}
	return strings.TrimSpace(op), lhs, rhs
}

func classifyPythonCallAssertion(callee string, call *gotreesitter.Node, src []byte, tsLang *gotreesitter.Language) (Assertion, bool) {
	line := nodeLine(call)
	text := compactSnippet(call.Text(src))

	// pytest.raises(...) / pytest.warns(...)
	if callee == "pytest.raises" || callee == "pytest.warns" {
		return Assertion{Kind: callee, Tier: TierModerate, Line: line, Text: text}, true
	}

	// Extract final method name
	method := callee
	if idx := strings.LastIndexByte(callee, '.'); idx >= 0 {
		method = callee[idx+1:]
	}

	// unittest self.assert*
	switch method {
	case "assertEqual", "assertEquals", "assertDictEqual", "assertListEqual",
		"assertTupleEqual", "assertSetEqual", "assertSequenceEqual",
		"assertMultiLineEqual", "assertAlmostEqual", "assertCountEqual":
		return Assertion{Kind: method, Tier: TierStrong, Line: line, Text: text}, true

	case "assertNotEqual", "assertNotEquals", "assertIn", "assertNotIn",
		"assertRaises", "assertRaisesRegex", "assertWarns", "assertWarnsRegex",
		"assertIsInstance", "assertNotIsInstance", "assertRegex", "assertNotRegex",
		"assertGreater", "assertGreaterEqual", "assertLess", "assertLessEqual",
		"assertIsNone", "assertIsNotNone", "assertIs", "assertIsNot",
		"assert_called_with", "assert_called_once_with", "assert_any_call", "assert_has_calls":
		return Assertion{Kind: method, Tier: TierModerate, Line: line, Text: text}, true

	case "assertTrue", "assertFalse", "assert_called", "assert_called_once":
		return Assertion{Kind: method, Tier: TierWeak, Line: line, Text: text}, true
	}

	return Assertion{}, false
}

func isPythonExceptSwallowed(exceptNode *gotreesitter.Node, src []byte, tsLang *gotreesitter.Language) bool {
	// Find block child inside except_clause
	for i := 0; i < exceptNode.NamedChildCount(); i++ {
		ch := exceptNode.NamedChild(i)
		if ch.Type(tsLang) == "block" {
			return isPythonBlockEmpty(ch, src, tsLang)
		}
	}
	return false
}

func isPythonBlockEmpty(block *gotreesitter.Node, src []byte, tsLang *gotreesitter.Language) bool {
	for i := 0; i < block.NamedChildCount(); i++ {
		ch := block.NamedChild(i)
		nt := ch.Type(tsLang)
		switch nt {
		case "comment", "pass_statement":
			continue
		case "expression_statement":
			// Check for ellipsis (...) or docstring
			if ch.NamedChildCount() == 1 {
				innerType := ch.NamedChild(0).Type(tsLang)
				if innerType == "ellipsis" || innerType == "string" {
					continue
				}
			}
			txt := strings.TrimSpace(ch.Text(src))
			if txt == "..." {
				continue
			}
			return false
		default:
			return false
		}
	}
	return true
}

func parsePythonMockCall(call *gotreesitter.Node, src []byte, tsLang *gotreesitter.Language, isDecorator bool) (MockCall, bool) {
	fn := call.ChildByFieldName("function", tsLang)
	args := call.ChildByFieldName("arguments", tsLang)
	if fn == nil || args == nil {
		return MockCall{}, false
	}
	callee := normalizePythonCallee(fn.Text(src))
	kind := callee
	if isDecorator {
		kind = "@" + callee
	}

	switch callee {
	case "patch", "mock.patch", "unittest.mock.patch", "mocker.patch", "patch.dict":
		target := extractPythonFirstStringArg(args, src, tsLang)
		if target == "" {
			return MockCall{}, false
		}
		return MockCall{
			Kind:   kind,
			Target: target,
			Line:   nodeLine(call),
			Text:   compactSnippet(call.Text(src)),
		}, true

	case "patch.object", "mock.patch.object", "unittest.mock.patch.object", "mocker.patch.object":
		named := collectNamedChildren(args)
		if len(named) == 0 {
			return MockCall{}, false
		}
		obj := strings.TrimSpace(named[0].Text(src))
		target := obj
		if len(named) >= 2 {
			attr := unquoteString(named[1].Text(src))
			if attr != "" {
				target = obj + "." + attr
			}
		}
		return MockCall{
			Kind:   kind,
			Target: target,
			Line:   nodeLine(call),
			Text:   compactSnippet(call.Text(src)),
		}, true

	case "monkeypatch.setattr":
		named := collectNamedChildren(args)
		if len(named) == 0 {
			return MockCall{}, false
		}
		first := named[0]
		if first.Type(tsLang) == "string" {
			return MockCall{
				Kind:   callee,
				Target: unquoteString(first.Text(src)),
				Line:   nodeLine(call),
				Text:   compactSnippet(call.Text(src)),
			}, true
		}
		target := strings.TrimSpace(first.Text(src))
		if len(named) >= 2 && named[1].Type(tsLang) == "string" {
			target = target + "." + unquoteString(named[1].Text(src))
		}
		return MockCall{
			Kind:   callee,
			Target: target,
			Line:   nodeLine(call),
			Text:   compactSnippet(call.Text(src)),
		}, true
	}

	return MockCall{}, false
}

func extractPythonFirstStringArg(args *gotreesitter.Node, src []byte, tsLang *gotreesitter.Language) string {
	for i := 0; i < args.NamedChildCount(); i++ {
		ch := args.NamedChild(i)
		if ch.Type(tsLang) == "string" {
			return unquoteString(ch.Text(src))
		}
		if ch.Type(tsLang) == "keyword_argument" {
			k := ch.ChildByFieldName("name", tsLang)
			v := ch.ChildByFieldName("value", tsLang)
			if k != nil && k.Text(src) == "target" && v != nil && v.Type(tsLang) == "string" {
				return unquoteString(v.Text(src))
			}
		}
	}
	return ""
}
