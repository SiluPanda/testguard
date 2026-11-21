package analyzer

import (
	"regexp"
	"strings"

	"github.com/odvcencio/gotreesitter"
)

var (
	// Inline allow directive:
	//   // testguard:allow <reason>
	//   // testguard:allow(RULE_ID) <reason>
	//   # testguard:allow <reason>
	//   // testguard:allow-file <reason>
	reAllowDirective = regexp.MustCompile(`(?i)\btestguard:allow(-file)?(?:\(([A-Z_]+)\))?\s*:?\s*(.+)$`)

	// JS/TS comment suppressions
	reTSIgnore       = regexp.MustCompile(`@ts-ignore\b`)
	reTSExpectError  = regexp.MustCompile(`@ts-expect-error\b`)
	reTSNoCheck      = regexp.MustCompile(`@ts-nocheck\b`)
	reEslintDisable  = regexp.MustCompile(`\beslint-disable(?:-next-line|-line)?\b`)
	reBiomeIgnore    = regexp.MustCompile(`\bbiome-ignore\b`)
	reCoverageIgnore = regexp.MustCompile(`\b(?:istanbul|c8|v8)\s+ignore\b`)

	// Python comment suppressions
	rePyTypeIgnore   = regexp.MustCompile(`(?i)\btype:\s*ignore\b`)
	rePyNoqa         = regexp.MustCompile(`(?i)\bnoqa\b`)
	rePyPylintDis    = regexp.MustCompile(`(?i)\bpylint:\s*disable\b`)
	rePyPragmaNoCov  = regexp.MustCompile(`(?i)\bpragma:\s*no\s+cover\b`)
	rePyRightIgnore  = regexp.MustCompile(`(?i)\bpyright:\s*ignore\b`)
	rePyMypyIgnore   = regexp.MustCompile(`(?i)\bmypy:\s*ignore-errors\b`)

	// Go comment suppressions
	reGoNoLint     = regexp.MustCompile(`^//\s*nolint\b`)
	reGoLintIgnore = regexp.MustCompile(`^//\s*lint:ignore\b`)

	// Rust attribute suppressions
	reRustAllowAttr = regexp.MustCompile(`^#!?\[\s*allow\s*\(([^)]*)\)\s*\]$`)
)

func extractDirectivesAndSuppressions(root *gotreesitter.Node, src []byte, tsLang *gotreesitter.Language, lang Language, snap *FileSnapshot) {
	gotreesitter.Walk(root, func(node *gotreesitter.Node, _ int) gotreesitter.WalkAction {
		nt := node.Type(tsLang)
		switch nt {
		case "comment", "line_comment", "block_comment":
			text := strings.TrimSpace(node.Text(src))
			line := nodeLine(node)
			// Check inline allow directives first.
			if dir, ok := parseAllowDirective(text, line); ok {
				snap.AllowDirectives = append(snap.AllowDirectives, dir)
			}
			// Do not double-flag a testguard:allow comment that happens to quote a suppression name in its reason.
			if isPureAllowComment(text) {
				return gotreesitter.WalkContinue
			}
			extractCommentSuppressions(text, line, lang, snap)
		case "attribute_item", "inner_attribute_item":
			if lang == LangRust {
				text := strings.TrimSpace(node.Text(src))
				if reRustAllowAttr.MatchString(text) {
					snap.Suppressions = append(snap.Suppressions, Suppression{
						Kind: "#[allow(...)]",
						Line: nodeLine(node),
						Text: compactSnippet(text),
					})
				}
			}
		}
		return gotreesitter.WalkContinue
	})
}

func isPureAllowComment(comment string) bool {
	stripped := stripCommentDelimiters(comment)
	return strings.HasPrefix(strings.ToLower(strings.TrimSpace(stripped)), "testguard:allow")
}

func stripCommentDelimiters(c string) string {
	c = strings.TrimSpace(c)
	switch {
	case strings.HasPrefix(c, "//"):
		return strings.TrimSpace(strings.TrimPrefix(c, "//"))
	case strings.HasPrefix(c, "#"):
		return strings.TrimSpace(strings.TrimPrefix(c, "#"))
	case strings.HasPrefix(c, "/*"):
		c = strings.TrimPrefix(c, "/*")
		c = strings.TrimSuffix(c, "*/")
		return strings.TrimSpace(c)
	default:
		return c
	}
}

func parseAllowDirective(comment string, line int) (AllowDirective, bool) {
	// For multiline block comments, inspect line by line.
	stripped := stripCommentDelimiters(comment)
	m := reAllowDirective.FindStringSubmatch(stripped)
	if len(m) == 0 {
		return AllowDirective{}, false
	}
	reason := strings.TrimSpace(strings.TrimSuffix(m[3], "*/"))
	if len(reason) < 3 {
		// Require a meaningful reason so bare `// testguard:allow` cannot silently bypass checks.
		return AllowDirective{}, false
	}
	return AllowDirective{
		Line:     line,
		RuleID:   strings.ToUpper(strings.TrimSpace(m[2])),
		Reason:   reason,
		FileWide: strings.EqualFold(m[1], "-file"),
	}, true
}

func extractCommentSuppressions(text string, line int, lang Language, snap *FileSnapshot) {
	// If the comment has a trailing testguard:allow directive, inspect only the portion before it.
	inspect := text
	if idx := strings.Index(strings.ToLower(inspect), "testguard:allow"); idx >= 0 {
		inspect = inspect[:idx]
	}

	switch lang {
	case LangTypeScript, LangTSX, LangJavaScript:
		if reTSIgnore.MatchString(inspect) {
			snap.Suppressions = append(snap.Suppressions, Suppression{Kind: "@ts-ignore", Line: line, Text: compactSnippet(text)})
		}
		if reTSExpectError.MatchString(inspect) {
			snap.Suppressions = append(snap.Suppressions, Suppression{Kind: "@ts-expect-error", Line: line, Text: compactSnippet(text)})
		}
		if reTSNoCheck.MatchString(inspect) {
			snap.Suppressions = append(snap.Suppressions, Suppression{Kind: "@ts-nocheck", Line: line, Text: compactSnippet(text)})
		}
		if reEslintDisable.MatchString(inspect) {
			snap.Suppressions = append(snap.Suppressions, Suppression{Kind: "eslint-disable", Line: line, Text: compactSnippet(text)})
		}
		if reBiomeIgnore.MatchString(inspect) {
			snap.Suppressions = append(snap.Suppressions, Suppression{Kind: "biome-ignore", Line: line, Text: compactSnippet(text)})
		}
		if reCoverageIgnore.MatchString(inspect) {
			snap.Suppressions = append(snap.Suppressions, Suppression{Kind: "coverage-ignore", Line: line, Text: compactSnippet(text)})
		}

	case LangPython:
		if rePyTypeIgnore.MatchString(inspect) {
			snap.Suppressions = append(snap.Suppressions, Suppression{Kind: "# type: ignore", Line: line, Text: compactSnippet(text)})
		}
		if rePyNoqa.MatchString(inspect) {
			snap.Suppressions = append(snap.Suppressions, Suppression{Kind: "# noqa", Line: line, Text: compactSnippet(text)})
		}
		if rePyPylintDis.MatchString(inspect) {
			snap.Suppressions = append(snap.Suppressions, Suppression{Kind: "# pylint: disable", Line: line, Text: compactSnippet(text)})
		}
		if rePyPragmaNoCov.MatchString(inspect) {
			snap.Suppressions = append(snap.Suppressions, Suppression{Kind: "# pragma: no cover", Line: line, Text: compactSnippet(text)})
		}
		if rePyRightIgnore.MatchString(inspect) {
			snap.Suppressions = append(snap.Suppressions, Suppression{Kind: "# pyright: ignore", Line: line, Text: compactSnippet(text)})
		}
		if rePyMypyIgnore.MatchString(inspect) {
			snap.Suppressions = append(snap.Suppressions, Suppression{Kind: "# mypy: ignore-errors", Line: line, Text: compactSnippet(text)})
		}

	case LangGo:
		if reGoNoLint.MatchString(inspect) {
			snap.Suppressions = append(snap.Suppressions, Suppression{Kind: "//nolint", Line: line, Text: compactSnippet(text)})
		}
		if reGoLintIgnore.MatchString(inspect) {
			snap.Suppressions = append(snap.Suppressions, Suppression{Kind: "//lint:ignore", Line: line, Text: compactSnippet(text)})
		}
	}
}
