package analyzer

import (
	"strings"

	"github.com/odvcencio/gotreesitter"
)

type jsSuiteFrame struct {
	name       string
	skipMarker *SkipMarker
	paramCount int
}

func analyzeJSTS(root *gotreesitter.Node, src []byte, tsLang *gotreesitter.Language, snap *FileSnapshot) {
	if !snap.IsTestFile {
		extractJSTSProdSymbols(root, src, tsLang, snap)
		return
	}

	// Collect top-level / module-level helper functions first so we know their assertion counts.
	collectJSTSHelpers(root, src, tsLang, snap)

	// Walk AST tracking describe(...) suite frames.
	walkJSTS(root, src, tsLang, snap, nil)
}

func extractJSTSProdSymbols(root *gotreesitter.Node, src []byte, tsLang *gotreesitter.Language, snap *FileSnapshot) {
	seen := map[string]bool{}
	addSym := func(s string) {
		s = strings.TrimSpace(s)
		if len(s) >= 2 && !seen[s] {
			seen[s] = true
			snap.ExportedSyms = append(snap.ExportedSyms, s)
		}
	}

	gotreesitter.Walk(root, func(node *gotreesitter.Node, _ int) gotreesitter.WalkAction {
		nt := node.Type(tsLang)
		switch nt {
		case "function_declaration", "generator_function_declaration", "class_declaration",
			"abstract_class_declaration", "interface_declaration", "type_alias_declaration", "enum_declaration":
			if nameNode := node.ChildByFieldName("name", tsLang); nameNode != nil {
				addSym(nameNode.Text(src))
			}
		case "method_definition":
			if nameNode := node.ChildByFieldName("name", tsLang); nameNode != nil {
				name := nameNode.Text(src)
				if name != "constructor" {
					addSym(name)
				}
			}
		case "variable_declarator":
			// Only capture top-level / exported variable declarations (e.g. export const verifyToken = ...)
			parent := node.Parent()
			if parent != nil && parent.Parent() != nil {
				gp := parent.Parent().Type(tsLang)
				if gp == "program" || gp == "export_statement" {
					if nameNode := node.ChildByFieldName("name", tsLang); nameNode != nil {
						addSym(nameNode.Text(src))
					}
				}
			}
		}
		return gotreesitter.WalkContinue
	})
}

func collectJSTSHelpers(root *gotreesitter.Node, src []byte, tsLang *gotreesitter.Language, snap *FileSnapshot) {
	gotreesitter.Walk(root, func(node *gotreesitter.Node, _ int) gotreesitter.WalkAction {
		nt := node.Type(tsLang)
		switch nt {
		case "function_declaration":
			nameNode := node.ChildByFieldName("name", tsLang)
			body := node.ChildByFieldName("body", tsLang)
			if nameNode != nil && body != nil {
				asserts, _, _ := extractJSTSAssertionsAndHelpers(body, src, tsLang)
				if len(asserts) > 0 {
					snap.HelperFuncs = append(snap.HelperFuncs, HelperFunc{
						Name:           nameNode.Text(src),
						StartLine:      nodeLine(node),
						EndLine:        nodeEndLine(node),
						AssertionCount: len(asserts),
					})
				}
			}
		case "variable_declarator":
			nameNode := node.ChildByFieldName("name", tsLang)
			valNode := node.ChildByFieldName("value", tsLang)
			if nameNode != nil && valNode != nil {
				vt := valNode.Type(tsLang)
				if vt == "arrow_function" || vt == "function_expression" || vt == "function" {
					if body := valNode.ChildByFieldName("body", tsLang); body != nil {
						asserts, _, _ := extractJSTSAssertionsAndHelpers(body, src, tsLang)
						if len(asserts) > 0 {
							snap.HelperFuncs = append(snap.HelperFuncs, HelperFunc{
								Name:           nameNode.Text(src),
								StartLine:      nodeLine(node),
								EndLine:        nodeEndLine(node),
								AssertionCount: len(asserts),
							})
						}
					}
				}
			}
		}
		return gotreesitter.WalkContinue
	})
}

func walkJSTS(node *gotreesitter.Node, src []byte, tsLang *gotreesitter.Language, snap *FileSnapshot, suites []jsSuiteFrame) {
	if node == nil {
		return
	}
	if node.Type(tsLang) == "call_expression" {
		// Check for mock/spy calls anywhere in test files.
		if mock, ok := parseJSTSMockCall(node, src, tsLang); ok {
			snap.Mocks = append(snap.Mocks, mock)
		}

		// Check if this is a describe/suite call.
		if frame, body, ok := parseJSTSDescribeCall(node, src, tsLang); ok {
			nextSuites := append(append([]jsSuiteFrame(nil), suites...), frame)
			if body != nil {
				walkJSTS(body, src, tsLang, snap, nextSuites)
			}
			return
		}

		// Check if this is a test/it call.
		if tc, ok := parseJSTSTestCall(node, src, tsLang, snap.Language, suites); ok {
			snap.Tests = append(snap.Tests, tc)
			// Still inspect body for mocks nested inside the test.
			if body := findJSTSCallbackBody(node, tsLang); body != nil {
				extractJSTSMocksInSubtree(body, src, tsLang, snap)
			}
			return
		}
	}

	for i := 0; i < node.ChildCount(); i++ {
		walkJSTS(node.Child(i), src, tsLang, snap, suites)
	}
}

func extractJSTSMocksInSubtree(node *gotreesitter.Node, src []byte, tsLang *gotreesitter.Language, snap *FileSnapshot) {
	gotreesitter.Walk(node, func(n *gotreesitter.Node, _ int) gotreesitter.WalkAction {
		if n.Type(tsLang) == "call_expression" {
			if mock, ok := parseJSTSMockCall(n, src, tsLang); ok {
				snap.Mocks = append(snap.Mocks, mock)
			}
		}
		return gotreesitter.WalkContinue
	})
}

func parseJSTSDescribeCall(call *gotreesitter.Node, src []byte, tsLang *gotreesitter.Language) (jsSuiteFrame, *gotreesitter.Node, bool) {
	fnNode := call.ChildByFieldName("function", tsLang)
	argsNode := call.ChildByFieldName("arguments", tsLang)
	if fnNode == nil || argsNode == nil {
		return jsSuiteFrame{}, nil, false
	}

	// Support describe.each(cases)("name", fn)
	if fnNode.Type(tsLang) == "call_expression" {
		innerFn := fnNode.ChildByFieldName("function", tsLang)
		innerArgs := fnNode.ChildByFieldName("arguments", tsLang)
		if innerFn != nil {
			callee := normalizeJSTSCallee(innerFn.Text(src))
			if isDescribeEachCallee(callee) {
				name := extractFirstStringArg(argsNode, src, tsLang)
				body := findJSTSCallbackBody(call, tsLang)
				frame := jsSuiteFrame{
					name:       name,
					paramCount: countJSTSEachCases(innerArgs, src, tsLang),
				}
				if marker := detectJSTSCalleeSkipMarker(callee, nodeLine(call)); marker != nil {
					frame.skipMarker = marker
				}
				return frame, body, true
			}
		}
		return jsSuiteFrame{}, nil, false
	}

	callee := normalizeJSTSCallee(fnNode.Text(src))
	switch callee {
	case "describe", "describe.skip", "describe.only", "xdescribe", "fdescribe", "suite", "suite.skip", "suite.only", "test.describe", "test.describe.skip", "test.describe.only":
		name := extractFirstStringArg(argsNode, src, tsLang)
		body := findJSTSCallbackBody(call, tsLang)
		frame := jsSuiteFrame{name: name}
		if marker := detectJSTSCalleeSkipMarker(callee, nodeLine(call)); marker != nil {
			frame.skipMarker = marker
		}
		return frame, body, true
	}
	return jsSuiteFrame{}, nil, false
}

func parseJSTSTestCall(call *gotreesitter.Node, src []byte, tsLang *gotreesitter.Language, lang Language, suites []jsSuiteFrame) (TestCase, bool) {
	fnNode := call.ChildByFieldName("function", tsLang)
	argsNode := call.ChildByFieldName("arguments", tsLang)
	if fnNode == nil || argsNode == nil {
		return TestCase{}, false
	}

	var (
		callee          string
		isParameterized bool
		paramCount      int
	)

	// Handle it.each(cases)("name", fn) / test.each(cases)("name", fn) / test.for(cases)("name", fn)
	if fnNode.Type(tsLang) == "call_expression" {
		innerFn := fnNode.ChildByFieldName("function", tsLang)
		innerArgs := fnNode.ChildByFieldName("arguments", tsLang)
		if innerFn == nil {
			return TestCase{}, false
		}
		innerCallee := normalizeJSTSCallee(innerFn.Text(src))
		if !isTestEachCallee(innerCallee) {
			return TestCase{}, false
		}
		callee = innerCallee
		isParameterized = true
		paramCount = countJSTSEachCases(innerArgs, src, tsLang)
		if paramCount == 0 {
			paramCount = 1
		}
	} else if fnNode.Type(tsLang) == "tagged_template_expression" {
		// Handle it.each`...`("name", fn)
		innerFn := fnNode.ChildByFieldName("function", tsLang)
		if innerFn == nil {
			return TestCase{}, false
		}
		innerCallee := normalizeJSTSCallee(innerFn.Text(src))
		if !isTestEachCallee(innerCallee) {
			return TestCase{}, false
		}
		callee = innerCallee
		isParameterized = true
		paramCount = countJSTSTemplateTableRows(fnNode, src, tsLang)
	} else {
		callee = normalizeJSTSCallee(fnNode.Text(src))
		if !isJSTSTestCallee(callee) {
			return TestCase{}, false
		}
	}

	// Avoid false-matching test.skip() with 0 args called inside another test (we handle body skips separately)
	// or test.describe(...) (handled above).
	namedArgs := collectNamedChildren(argsNode)
	if len(namedArgs) == 0 {
		return TestCase{}, false
	}

	simpleName := extractFirstStringArg(argsNode, src, tsLang)
	if simpleName == "" {
		// Must have at least a callback or string name to be a test definition.
		if findJSTSCallbackBody(call, tsLang) == nil {
			return TestCase{}, false
		}
		simpleName = compactSnippet(namedArgs[0].Text(src))
	}

	// Inherit suite prefix and suite-level skip/param counts.
	var nameParts []string
	var skipMarkers []SkipMarker
	suiteParamMult := 1
	for _, sf := range suites {
		if sf.name != "" {
			nameParts = append(nameParts, sf.name)
		}
		if sf.skipMarker != nil {
			skipMarkers = append(skipMarkers, *sf.skipMarker)
		}
		if sf.paramCount > 0 {
			isParameterized = true
			suiteParamMult *= sf.paramCount
		}
	}
	nameParts = append(nameParts, simpleName)
	fullName := strings.Join(nameParts, " > ")

	if marker := detectJSTSCalleeSkipMarker(callee, nodeLine(call)); marker != nil {
		skipMarkers = append(skipMarkers, *marker)
	}

	if isParameterized {
		if paramCount == 0 {
			paramCount = 1
		}
		paramCount *= suiteParamMult
	}

	body := findJSTSCallbackBody(call, tsLang)
	var (
		assertions      []Assertion
		swallowed       []SwallowedError
		calledHelpers   []string
		rawBody         string
		bodyEmpty       bool
	)
	if body != nil {
		rawBody = body.Text(src)
		bodyEmpty = isJSTSBlockEmpty(body, tsLang)
		assertions, swallowed, calledHelpers = extractJSTSAssertionsAndHelpers(body, src, tsLang)
		bodySkips := extractJSTSBodySkips(body, src, tsLang)
		skipMarkers = append(skipMarkers, bodySkips...)
	} else if strings.HasSuffix(callee, ".todo") {
		bodyEmpty = true
	}

	return TestCase{
		Name:            fullName,
		SimpleName:      simpleName,
		StartLine:       nodeLine(call),
		EndLine:         nodeEndLine(call),
		Language:        lang,
		Skipped:         len(skipMarkers) > 0,
		SkipMarkers:     skipMarkers,
		ParamCount:      paramCount,
		IsParameterized: isParameterized,
		RawBody:         rawBody,
		Assertions:      assertions,
		SwallowedErrors: swallowed,
		CalledHelpers:   calledHelpers,
		BodyEmpty:       bodyEmpty,
	}, true
}

func normalizeJSTSCallee(s string) string {
	return strings.Join(strings.Fields(strings.TrimSpace(s)), "")
}

func isJSTSTestCallee(c string) bool {
	switch c {
	case "it", "test", "it.skip", "test.skip", "xit", "xtest",
		"it.only", "test.only", "fit", "ftest",
		"it.todo", "test.todo", "it.concurrent", "test.concurrent",
		"it.concurrent.skip", "test.concurrent.skip",
		"it.concurrent.only", "test.concurrent.only",
		"it.fails", "test.fails", "test.fixme":
		return true
	}
	return false
}

func isTestEachCallee(c string) bool {
	switch c {
	case "it.each", "test.each", "it.for", "test.for",
		"it.skip.each", "test.skip.each", "it.only.each", "test.only.each",
		"it.concurrent.each", "test.concurrent.each":
		return true
	}
	return false
}

func isDescribeEachCallee(c string) bool {
	switch c {
	case "describe.each", "describe.for", "describe.skip.each", "describe.only.each":
		return true
	}
	return false
}

func detectJSTSCalleeSkipMarker(callee string, line int) *SkipMarker {
	switch {
	case strings.Contains(callee, ".skip") || callee == "xit" || callee == "xtest" || callee == "xdescribe":
		return &SkipMarker{Kind: "skip", Text: callee, Line: line}
	case strings.Contains(callee, ".only") || callee == "fit" || callee == "ftest" || callee == "fdescribe":
		return &SkipMarker{Kind: "only", Text: callee, Line: line}
	case strings.Contains(callee, ".todo"):
		return &SkipMarker{Kind: "todo", Text: callee, Line: line}
	case callee == "it.fails" || callee == "test.fails" || callee == "test.fixme":
		return &SkipMarker{Kind: "xfail", Text: callee, Line: line}
	}
	return nil
}

func extractFirstStringArg(args *gotreesitter.Node, src []byte, tsLang *gotreesitter.Language) string {
	for i := 0; i < args.NamedChildCount(); i++ {
		ch := args.NamedChild(i)
		nt := ch.Type(tsLang)
		if nt == "string" || nt == "template_string" {
			return unquoteString(ch.Text(src))
		}
		break
	}
	return ""
}

func findJSTSCallbackBody(call *gotreesitter.Node, tsLang *gotreesitter.Language) *gotreesitter.Node {
	args := call.ChildByFieldName("arguments", tsLang)
	if args == nil {
		return nil
	}
	for i := 0; i < args.NamedChildCount(); i++ {
		ch := args.NamedChild(i)
		nt := ch.Type(tsLang)
		if nt == "arrow_function" || nt == "function_expression" || nt == "function" {
			return ch.ChildByFieldName("body", tsLang)
		}
	}
	return nil
}

func countJSTSEachCases(args *gotreesitter.Node, src []byte, tsLang *gotreesitter.Language) int {
	if args == nil {
		return 0
	}
	for i := 0; i < args.NamedChildCount(); i++ {
		ch := args.NamedChild(i)
		if ch.Type(tsLang) == "array" {
			return ch.NamedChildCount()
		}
	}
	return 1
}

func countJSTSTemplateTableRows(tagged *gotreesitter.Node, src []byte, tsLang *gotreesitter.Language) int {
	text := tagged.Text(src)
	lines := strings.Split(text, "\n")
	rows := 0
	for _, l := range lines {
		if strings.Contains(l, "|") {
			rows++
		}
	}
	if rows > 1 {
		return rows - 1 // subtract header row
	}
	if rows == 1 {
		return 1
	}
	return 2
}

func isJSTSBlockEmpty(body *gotreesitter.Node, tsLang *gotreesitter.Language) bool {
	if body == nil {
		return true
	}
	if body.Type(tsLang) != "statement_block" {
		return false
	}
	for i := 0; i < body.NamedChildCount(); i++ {
		nt := body.NamedChild(i).Type(tsLang)
		if nt != "comment" && nt != "empty_statement" {
			return false
		}
	}
	return true
}

func extractJSTSBodySkips(body *gotreesitter.Node, src []byte, tsLang *gotreesitter.Language) []SkipMarker {
	var markers []SkipMarker
	gotreesitter.Walk(body, func(node *gotreesitter.Node, _ int) gotreesitter.WalkAction {
		if node.Type(tsLang) == "call_expression" {
			fn := node.ChildByFieldName("function", tsLang)
			if fn != nil {
				c := normalizeJSTSCallee(fn.Text(src))
				switch c {
				case "test.skip", "it.skip", "this.skip", "ctx.skip", "t.skip", "test.fixme":
					markers = append(markers, SkipMarker{
						Kind: "skip",
						Text: compactSnippet(node.Text(src)),
						Line: nodeLine(node),
					})
				}
			}
		}
		return gotreesitter.WalkContinue
	})
	return markers
}

func extractJSTSAssertionsAndHelpers(body *gotreesitter.Node, src []byte, tsLang *gotreesitter.Language) ([]Assertion, []SwallowedError, []string) {
	var (
		assertions []Assertion
		swallowed  []SwallowedError
		helpers    []string
		seenHelper = map[string]bool{}
	)

	gotreesitter.Walk(body, func(node *gotreesitter.Node, _ int) gotreesitter.WalkAction {
		nt := node.Type(tsLang)
		switch nt {
		case "catch_clause":
			catchBody := node.ChildByFieldName("body", tsLang)
			if isJSTSBlockEmpty(catchBody, tsLang) {
				swallowed = append(swallowed, SwallowedError{
					Kind: "empty_catch",
					Line: nodeLine(node),
					Text: compactSnippet(node.Text(src)),
				})
			}
		case "call_expression":
			if a, ok := parseJSTSAssertion(node, src, tsLang); ok {
				assertions = append(assertions, a)
				return gotreesitter.WalkSkipChildren
			}
			// Track direct local helper calls (e.g. assertValidUser(res))
			if fn := node.ChildByFieldName("function", tsLang); fn != nil && fn.Type(tsLang) == "identifier" {
				name := fn.Text(src)
				if name != "expect" && name != "assert" && !seenHelper[name] {
					seenHelper[name] = true
					helpers = append(helpers, name)
				}
			}
		}
		return gotreesitter.WalkContinue
	})

	return assertions, swallowed, helpers
}

func parseJSTSAssertion(call *gotreesitter.Node, src []byte, tsLang *gotreesitter.Language) (Assertion, bool) {
	fn := call.ChildByFieldName("function", tsLang)
	if fn == nil {
		return Assertion{}, false
	}

	// Case 1: expect(...)[.not|.resolves|.rejects].<matcher>(...)
	if fn.Type(tsLang) == "member_expression" {
		prop := fn.ChildByFieldName("property", tsLang)
		obj := fn.ChildByFieldName("object", tsLang)
		if prop != nil && obj != nil {
			matcher := prop.Text(src)
			if expectCall := findRootExpectCall(obj, src, tsLang); expectCall != nil {
				tier := classifyJSTSMatcher(matcher, expectCall, call, src, tsLang)
				if tier > 0 {
					return Assertion{
						Kind: matcher,
						Tier: tier,
						Line: nodeLine(call),
						Text: compactSnippet(call.Text(src)),
					}, true
				}
			}
			// Case 2: assert.<method>(...)
			objText := normalizeJSTSCallee(obj.Text(src))
			if objText == "assert" || strings.HasSuffix(objText, ".assert") {
				tier := classifyNodeAssertMethod(matcher, call, src, tsLang)
				if tier > 0 {
					return Assertion{
						Kind: "assert." + matcher,
						Tier: tier,
						Line: nodeLine(call),
						Text: compactSnippet(call.Text(src)),
					}, true
				}
			}
		}
	}

	// Case 3: bare assert(expr)
	if fn.Type(tsLang) == "identifier" && fn.Text(src) == "assert" {
		tier := classifyBareJSAssert(call, src, tsLang)
		return Assertion{
			Kind: "assert",
			Tier: tier,
			Line: nodeLine(call),
			Text: compactSnippet(call.Text(src)),
		}, true
	}

	return Assertion{}, false
}

func findRootExpectCall(node *gotreesitter.Node, src []byte, tsLang *gotreesitter.Language) *gotreesitter.Node {
	cur := node
	for cur != nil {
		switch cur.Type(tsLang) {
		case "call_expression":
			fn := cur.ChildByFieldName("function", tsLang)
			if fn != nil {
				c := normalizeJSTSCallee(fn.Text(src))
				if c == "expect" || c == "expect.soft" || c == "expect.poll" {
					return cur
				}
			}
			return nil
		case "member_expression":
			prop := cur.ChildByFieldName("property", tsLang)
			if prop != nil {
				p := prop.Text(src)
				if p == "not" || p == "resolves" || p == "rejects" || p == "to" || p == "be" || p == "have" || p == "deep" {
					cur = cur.ChildByFieldName("object", tsLang)
					continue
				}
			}
			return nil
		default:
			return nil
		}
	}
	return nil
}

func classifyJSTSMatcher(matcher string, expectCall, matcherCall *gotreesitter.Node, src []byte, tsLang *gotreesitter.Language) AssertionTier {
	// Detect tautologies like expect(true).toBe(true), expect(1).toEqual(1), expect(x).toBe(x)
	if matcher == "toBe" || matcher == "toEqual" || matcher == "toStrictEqual" {
		lhs := firstArgText(expectCall, src, tsLang)
		rhs := firstArgText(matcherCall, src, tsLang)
		if lhs != "" && rhs != "" && lhs == rhs {
			return TierWeak
		}
	}

	switch matcher {
	case "toStrictEqual", "toEqual", "toBe", "toMatchObject",
		"toMatchSnapshot", "toMatchInlineSnapshot",
		"toHaveLength", "toHaveProperty", "toBeCloseTo",
		"equal", "eql", "deepEqual":
		return TierStrong

	case "toContain", "toContainEqual", "toThrow", "toThrowError",
		"toHaveBeenCalledWith", "toHaveBeenLastCalledWith", "toHaveBeenNthCalledWith",
		"toHaveReturnedWith", "toHaveLastReturnedWith", "toHaveBeenCalledTimes",
		"toMatch", "toBeInstanceOf",
		"toBeGreaterThan", "toBeGreaterThanOrEqual",
		"toBeLessThan", "toBeLessThanOrEqual",
		"toBeNull", "toBeUndefined", "toBeNaN",
		"include", "contain", "throw":
		return TierModerate

	case "toBeTruthy", "toBeDefined", "toBeFalsy",
		"toHaveBeenCalled", "toBeCalled", "toHaveReturned", "ok":
		return TierWeak
	}
	// Any other expect(...).toXxx matcher defaults to Moderate so custom matchers aren't missed.
	if strings.HasPrefix(matcher, "to") {
		return TierModerate
	}
	return 0
}

func classifyNodeAssertMethod(method string, call *gotreesitter.Node, src []byte, tsLang *gotreesitter.Language) AssertionTier {
	switch method {
	case "strictEqual", "deepStrictEqual", "deepEqual", "equal", "isStrictlyEqual":
		return TierStrong
	case "notEqual", "notStrictEqual", "notDeepEqual", "notDeepStrictEqual",
		"throws", "doesNotThrow", "rejects", "doesNotReject",
		"match", "doesNotMatch", "include", "includes", "isAbove", "isBelow", "lengthOf":
		return TierModerate
	case "ok", "isOk", "isTrue", "isFalse", "exists", "isDefined":
		return TierWeak
	default:
		return TierModerate
	}
}

func classifyBareJSAssert(call *gotreesitter.Node, src []byte, tsLang *gotreesitter.Language) AssertionTier {
	args := call.ChildByFieldName("arguments", tsLang)
	if args == nil || args.NamedChildCount() == 0 {
		return TierWeak
	}
	arg := args.NamedChild(0)
	if arg.Type(tsLang) == "binary_expression" {
		op := arg.ChildByFieldName("operator", tsLang)
		if op != nil {
			switch op.Text(src) {
			case "===", "==":
				left := arg.ChildByFieldName("left", tsLang)
				right := arg.ChildByFieldName("right", tsLang)
				if left != nil && right != nil && strings.TrimSpace(left.Text(src)) == strings.TrimSpace(right.Text(src)) {
					return TierWeak
				}
				return TierStrong
			case "!==", "!=", "<", "<=", ">", ">=", "instanceof", "in":
				return TierModerate
			}
		}
	}
	return TierWeak
}

func firstArgText(call *gotreesitter.Node, src []byte, tsLang *gotreesitter.Language) string {
	args := call.ChildByFieldName("arguments", tsLang)
	if args == nil || args.NamedChildCount() == 0 {
		return ""
	}
	return strings.TrimSpace(args.NamedChild(0).Text(src))
}

func parseJSTSMockCall(call *gotreesitter.Node, src []byte, tsLang *gotreesitter.Language) (MockCall, bool) {
	fn := call.ChildByFieldName("function", tsLang)
	args := call.ChildByFieldName("arguments", tsLang)
	if fn == nil || args == nil {
		return MockCall{}, false
	}
	callee := normalizeJSTSCallee(fn.Text(src))
	switch callee {
	case "jest.mock", "vi.mock", "jest.doMock", "vi.doMock", "mock.module":
		target := extractFirstStringArg(args, src, tsLang)
		if target == "" {
			return MockCall{}, false
		}
		return MockCall{
			Kind:   callee,
			Target: target,
			Line:   nodeLine(call),
			Text:   compactSnippet(call.Text(src)),
		}, true
	case "jest.spyOn", "vi.spyOn", "sinon.stub", "sinon.spy":
		named := collectNamedChildren(args)
		if len(named) == 0 {
			return MockCall{}, false
		}
		obj := strings.TrimSpace(named[0].Text(src))
		target := obj
		if len(named) >= 2 {
			method := unquoteString(named[1].Text(src))
			if method != "" {
				target = obj + "." + method
			}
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

func collectNamedChildren(node *gotreesitter.Node) []*gotreesitter.Node {
	n := node.NamedChildCount()
	out := make([]*gotreesitter.Node, 0, n)
	for i := 0; i < n; i++ {
		out = append(out, node.NamedChild(i))
	}
	return out
}
