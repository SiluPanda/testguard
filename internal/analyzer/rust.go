package analyzer

import (
	"regexp"
	"strings"

	"github.com/odvcencio/gotreesitter"
)

var (
	reRustTestAttr        = regexp.MustCompile(`^#\[\s*(?:[a-zA-Z0-9_]+::)*test(?:\s*\(.*\))?\s*\]$`)
	reRustRstestAttr      = regexp.MustCompile(`^#\[\s*(?:rstest::)?rstest(?:\s*\(.*\))?\s*\]$`)
	reRustTestCaseAttr    = regexp.MustCompile(`^#\[\s*(?:test_case::)?(?:test_case|case)\s*\(.*\)\s*\]$`)
	reRustIgnoreAttr      = regexp.MustCompile(`^#\[\s*ignore(?:\s*=\s*".*")?\s*\]$`)
	reRustShouldPanicAttr = regexp.MustCompile(`^#\[\s*should_panic(?:\s*\((.*)\))?\s*\]$`)
	reRustCfgTestAttr     = regexp.MustCompile(`^#\[\s*cfg\s*\(\s*test\s*\)\s*\]$`)
	reRustMockStruct      = regexp.MustCompile(`^Mock([A-Z][A-Za-z0-9_]*)::(?:new|default)$`)
)

func analyzeRust(root *gotreesitter.Node, src []byte, tsLang *gotreesitter.Language, snap *FileSnapshot) {
	// Rust supports BOTH dedicated tests/*.rs files AND inline `#[cfg(test)] mod tests` inside src/*.rs.
	// Walk declaration containers so we accurately associate attributes with items and separate prod vs test code.
	walkRustItems(root, src, tsLang, snap, false, "")
}

func walkRustItems(container *gotreesitter.Node, src []byte, tsLang *gotreesitter.Language, snap *FileSnapshot, inTestMod bool, modPrefix string) {
	var pendingAttrs []*gotreesitter.Node

	for i := 0; i < container.NamedChildCount(); i++ {
		ch := container.NamedChild(i)
		nt := ch.Type(tsLang)

		if nt == "attribute_item" {
			pendingAttrs = append(pendingAttrs, ch)
			continue
		}
		if nt == "line_comment" || nt == "block_comment" {
			// Comments between an attribute and its item do not reset pendingAttrs.
			continue
		}

		attrs := pendingAttrs
		pendingAttrs = nil

		switch nt {
		case "mod_item":
			isCfgTest := inTestMod || hasRustCfgTestAttr(attrs, src)
			nameNode := ch.ChildByFieldName("name", tsLang)
			bodyNode := ch.ChildByFieldName("body", tsLang)
			nextPrefix := modPrefix
			if nameNode != nil {
				if nextPrefix != "" {
					nextPrefix += "::" + nameNode.Text(src)
				} else {
					nextPrefix = nameNode.Text(src)
				}
			}
			if bodyNode != nil {
				walkRustItems(bodyNode, src, tsLang, snap, isCfgTest, nextPrefix)
			}

		case "function_item":
			nameNode := ch.ChildByFieldName("name", tsLang)
			bodyNode := ch.ChildByFieldName("body", tsLang)
			if nameNode == nil {
				continue
			}
			fnName := nameNode.Text(src)
			isTest, skips, paramCount, attrAssertions := inspectRustTestAttrs(attrs, src)

			if isTest {
				snap.IsTestFile = true
				var (
					assertions []Assertion
					swallowed  []SwallowedError
					mocks      []MockCall
					helpers    []string
					rawBody    string
					bodyEmpty  bool
				)
				assertions = append(assertions, attrAssertions...)
				if bodyNode != nil {
					rawBody = bodyNode.Text(src)
					bodyEmpty = isRustBlockEmpty(bodyNode, tsLang)
					bodyAsserts, bodySwallowed, bodyMocks, bodyHelpers := extractRustBodyInfo(bodyNode, src, tsLang)
					assertions = append(assertions, bodyAsserts...)
					swallowed = append(swallowed, bodySwallowed...)
					mocks = append(mocks, bodyMocks...)
					helpers = append(helpers, bodyHelpers...)
				}
				snap.Mocks = append(snap.Mocks, mocks...)

				startLine := nodeLine(ch)
				if len(attrs) > 0 {
					startLine = nodeLine(attrs[0])
				}

				fullName := fnName
				if modPrefix != "" {
					fullName = modPrefix + "::" + fnName
				}

				snap.Tests = append(snap.Tests, TestCase{
					Name:            fullName,
					SimpleName:      fnName,
					StartLine:       startLine,
					EndLine:         nodeEndLine(ch),
					Language:        LangRust,
					Skipped:         len(skips) > 0,
					SkipMarkers:     skips,
					ParamCount:      paramCount,
					IsParameterized: paramCount > 0,
					RawBody:         rawBody,
					Assertions:      assertions,
					SwallowedErrors: swallowed,
					CalledHelpers:   helpers,
					BodyEmpty:       bodyEmpty,
				})
			} else if inTestMod || snap.IsTestFile {
				// Helper function inside test module/file
				if bodyNode != nil {
					bodyAsserts, _, bodyMocks, _ := extractRustBodyInfo(bodyNode, src, tsLang)
					snap.Mocks = append(snap.Mocks, bodyMocks...)
					if len(bodyAsserts) > 0 {
						snap.HelperFuncs = append(snap.HelperFuncs, HelperFunc{
							Name:           fnName,
							StartLine:      nodeLine(ch),
							EndLine:        nodeEndLine(ch),
							AssertionCount: len(bodyAsserts),
						})
					}
				}
			} else {
				// Production function
				addRustProdSym(snap, fnName)
			}

		case "struct_item", "enum_item", "trait_item", "type_item":
			if !inTestMod && !snap.IsTestFile {
				if nameNode := ch.ChildByFieldName("name", tsLang); nameNode != nil {
					addRustProdSym(snap, nameNode.Text(src))
				}
			}
			// Check #[automock] on traits in test or prod code
			for _, a := range attrs {
				if strings.Contains(a.Text(src), "automock") {
					if nameNode := ch.ChildByFieldName("name", tsLang); nameNode != nil {
						snap.Mocks = append(snap.Mocks, MockCall{
							Kind:   "mockall",
							Target: nameNode.Text(src),
							Line:   nodeLine(a),
							Text:   compactSnippet(a.Text(src)),
						})
					}
				}
			}

		case "impl_item":
			if !inTestMod && !snap.IsTestFile {
				if bodyNode := ch.ChildByFieldName("body", tsLang); bodyNode != nil {
					walkRustItems(bodyNode, src, tsLang, snap, false, modPrefix)
				}
			}

		case "macro_invocation":
			if inTestMod || snap.IsTestFile {
				if m, ok := parseRustMockMacro(ch, src, tsLang); ok {
					snap.Mocks = append(snap.Mocks, m)
				}
			}
		}
	}
}

func addRustProdSym(snap *FileSnapshot, sym string) {
	sym = strings.TrimSpace(sym)
	if len(sym) < 2 {
		return
	}
	for _, existing := range snap.ExportedSyms {
		if existing == sym {
			return
		}
	}
	snap.ExportedSyms = append(snap.ExportedSyms, sym)
}

func hasRustCfgTestAttr(attrs []*gotreesitter.Node, src []byte) bool {
	for _, a := range attrs {
		if reRustCfgTestAttr.MatchString(strings.TrimSpace(a.Text(src))) {
			return true
		}
	}
	return false
}

func inspectRustTestAttrs(attrs []*gotreesitter.Node, src []byte) (isTest bool, skips []SkipMarker, paramCount int, assertions []Assertion) {
	caseCount := 0
	for _, a := range attrs {
		text := strings.TrimSpace(a.Text(src))
		line := nodeLine(a)
		if reRustTestAttr.MatchString(text) || reRustRstestAttr.MatchString(text) {
			isTest = true
		}
		if reRustTestCaseAttr.MatchString(text) {
			isTest = true
			caseCount++
		}
		if reRustIgnoreAttr.MatchString(text) {
			skips = append(skips, SkipMarker{
				Kind: "ignore",
				Text: compactSnippet(text),
				Line: line,
			})
		}
		if m := reRustShouldPanicAttr.FindStringSubmatch(text); len(m) > 0 {
			if strings.Contains(m[1], "expected") {
				assertions = append(assertions, Assertion{
					Kind: "#[should_panic(expected)]",
					Tier: TierModerate,
					Line: line,
					Text: compactSnippet(text),
				})
			} else {
				assertions = append(assertions, Assertion{
					Kind: "#[should_panic]",
					Tier: TierWeak,
					Line: line,
					Text: compactSnippet(text),
				})
			}
		}
	}
	if caseCount > 0 {
		paramCount = caseCount
	}
	return isTest, skips, paramCount, assertions
}

func isRustBlockEmpty(block *gotreesitter.Node, tsLang *gotreesitter.Language) bool {
	for i := 0; i < block.NamedChildCount(); i++ {
		nt := block.NamedChild(i).Type(tsLang)
		if nt != "line_comment" && nt != "block_comment" {
			return false
		}
	}
	return true
}

func extractRustBodyInfo(body *gotreesitter.Node, src []byte, tsLang *gotreesitter.Language) ([]Assertion, []SwallowedError, []MockCall, []string) {
	var (
		assertions []Assertion
		swallowed  []SwallowedError
		mocks      []MockCall
		helpers    []string
		seenHelper = map[string]bool{}
	)

	gotreesitter.Walk(body, func(node *gotreesitter.Node, _ int) gotreesitter.WalkAction {
		nt := node.Type(tsLang)
		switch nt {
		case "macro_invocation":
			if a, ok := classifyRustMacroAssertion(node, src, tsLang); ok {
				assertions = append(assertions, a)
				return gotreesitter.WalkSkipChildren
			}
			if m, ok := parseRustMockMacro(node, src, tsLang); ok {
				mocks = append(mocks, m)
			}

		case "call_expression":
			fn := node.ChildByFieldName("function", tsLang)
			if fn != nil {
				fnText := strings.Join(strings.Fields(strings.TrimSpace(fn.Text(src))), "")
				// Mock<Name>::new() / Mock<Name>::default()
				if m := reRustMockStruct.FindStringSubmatch(fnText); len(m) == 2 {
					mocks = append(mocks, MockCall{
						Kind:   "mockall",
						Target: m[1],
						Line:   nodeLine(node),
						Text:   compactSnippet(node.Text(src)),
					})
				}
				// Track local helper calls
				if fn.Type(tsLang) == "identifier" {
					name := fn.Text(src)
					if !seenHelper[name] {
						seenHelper[name] = true
						helpers = append(helpers, name)
					}
				}
			}

		case "if_expression":
			// Detect `if let Err(_) = ... {}` swallowing errors
			txt := strings.TrimSpace(node.Text(src))
			if strings.HasPrefix(txt, "if let Err(") {
				if cons := node.ChildByFieldName("consequence", tsLang); cons != nil && isRustBlockEmpty(cons, tsLang) {
					swallowed = append(swallowed, SwallowedError{
						Kind: "empty_catch",
						Line: nodeLine(node),
						Text: compactSnippet(txt),
					})
				}
			}
		}
		return gotreesitter.WalkContinue
	})

	return assertions, swallowed, mocks, helpers
}

func classifyRustMacroAssertion(macro *gotreesitter.Node, src []byte, tsLang *gotreesitter.Language) (Assertion, bool) {
	macroNode := macro.ChildByFieldName("macro", tsLang)
	if macroNode == nil {
		return Assertion{}, false
	}
	name := strings.TrimSpace(macroNode.Text(src))
	short := name
	if idx := strings.LastIndex(name, "::"); idx >= 0 {
		short = name[idx+2:]
	}

	line := nodeLine(macro)
	text := compactSnippet(macro.Text(src))

	// Extract token_tree contents without outer () / [] / {}
	inner := ""
	for i := 0; i < macro.NamedChildCount(); i++ {
		ch := macro.NamedChild(i)
		if ch.Type(tsLang) == "token_tree" {
			t := strings.TrimSpace(ch.Text(src))
			if len(t) >= 2 {
				inner = strings.TrimSpace(t[1 : len(t)-1])
			}
			break
		}
	}

	switch short {
	case "assert_eq", "debug_assert_eq":
		// Check for tautology like assert_eq!(1, 1) or assert_eq!(x, x)
		parts := splitTopLevelComma(inner)
		if len(parts) >= 2 && strings.TrimSpace(parts[0]) == strings.TrimSpace(parts[1]) {
			return Assertion{Kind: short + "! tautology", Tier: TierWeak, Line: line, Text: text}, true
		}
		return Assertion{Kind: short + "!", Tier: TierStrong, Line: line, Text: text}, true

	case "assert_ne", "debug_assert_ne":
		return Assertion{Kind: short + "!", Tier: TierModerate, Line: line, Text: text}, true

	case "assert_matches":
		return Assertion{Kind: short + "!", Tier: TierStrong, Line: line, Text: text}, true

	case "assert", "debug_assert":
		tier, kind := classifyRustAssertInner(short, inner)
		return Assertion{Kind: kind, Tier: tier, Line: line, Text: text}, true
	}

	return Assertion{}, false
}

func classifyRustAssertInner(macroName, inner string) (AssertionTier, string) {
	parts := splitTopLevelComma(inner)
	expr := inner
	if len(parts) > 0 {
		expr = strings.TrimSpace(parts[0])
	}
	if expr == "true" || expr == "!false" || expr == "1 == 1" {
		return TierWeak, macroName + "!(true)"
	}
	if strings.Contains(expr, "matches!") {
		return TierModerate, macroName + "!(matches!)"
	}
	if idx := strings.Index(expr, "=="); idx >= 0 {
		lhs := strings.TrimSpace(expr[:idx])
		rhs := strings.TrimSpace(expr[idx+2:])
		if lhs == rhs {
			return TierWeak, macroName + "! tautology"
		}
		return TierStrong, macroName + "!(==)"
	}
	if strings.Contains(expr, "!=") || strings.Contains(expr, "<=") || strings.Contains(expr, ">=") ||
		strings.Contains(expr, "<") || strings.Contains(expr, ">") ||
		strings.Contains(expr, ".contains(") || strings.Contains(expr, ".is_err()") || strings.Contains(expr, ".is_ok()") {
		return TierModerate, macroName + "!(cond)"
	}
	return TierWeak, macroName + "!(expr)"
}

func parseRustMockMacro(macro *gotreesitter.Node, src []byte, tsLang *gotreesitter.Language) (MockCall, bool) {
	macroNode := macro.ChildByFieldName("macro", tsLang)
	if macroNode == nil {
		return MockCall{}, false
	}
	name := strings.TrimSpace(macroNode.Text(src))
	if name == "mock" || name == "mockall::mock" {
		txt := macro.Text(src)
		target := extractRustMockTargetFromMacro(txt)
		return MockCall{
			Kind:   "mockall",
			Target: target,
			Line:   nodeLine(macro),
			Text:   compactSnippet(txt),
		}, true
	}
	return MockCall{}, false
}

var reRustMockForTrait = regexp.MustCompile(`\b(?:impl|for|pub\s+struct)\s+([A-Za-z0-9_]+)`)

func extractRustMockTargetFromMacro(txt string) string {
	matches := reRustMockForTrait.FindAllStringSubmatch(txt, -1)
	for _, m := range matches {
		if len(m) == 2 && !strings.HasPrefix(m[1], "Mock") {
			return m[1]
		}
	}
	if len(matches) > 0 && len(matches[0]) == 2 {
		return strings.TrimPrefix(matches[0][1], "Mock")
	}
	return "mockall"
}

func splitTopLevelComma(s string) []string {
	var parts []string
	depth := 0
	inStr := false
	escape := false
	start := 0
	for i := 0; i < len(s); i++ {
		c := s[i]
		if inStr {
			if escape {
				escape = false
				continue
			}
			if c == '\\' {
				escape = true
			} else if c == '"' {
				inStr = false
			}
			continue
		}
		switch c {
		case '"':
			inStr = true
		case '(', '[', '{':
			depth++
		case ')', ']', '}':
			if depth > 0 {
				depth--
			}
		case ',':
			if depth == 0 {
				parts = append(parts, s[start:i])
				start = i + 1
			}
		}
	}
	parts = append(parts, s[start:])
	return parts
}
