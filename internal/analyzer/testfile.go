package analyzer

import (
	"path/filepath"
	"strings"
)

// DetectLanguage determines the supported language for a file path based on extension.
func DetectLanguage(path string) Language {
	ext := strings.ToLower(filepath.Ext(path))
	switch ext {
	case ".ts", ".mts", ".cts":
		return LangTypeScript
	case ".tsx":
		return LangTSX
	case ".js", ".jsx", ".mjs", ".cjs":
		return LangJavaScript
	case ".py", ".pyi":
		return LangPython
	case ".go":
		return LangGo
	case ".rs":
		return LangRust
	default:
		return LangUnknown
	}
}

// IsTestFilePath returns true if the repo-relative path follows standard test file conventions
// for its language, or matches any extra custom predicate.
func IsTestFilePath(path string, lang Language) bool {
	norm := filepath.ToSlash(strings.TrimPrefix(path, "./"))
	base := strings.ToLower(filepath.Base(norm))
	lower := strings.ToLower(norm)
	parts := strings.Split(lower, "/")

	inTestDir := false
	for _, seg := range parts[:len(parts)-1] {
		switch seg {
		case "test", "tests", "__tests__", "spec", "specs":
			inTestDir = true
		}
	}

	switch lang {
	case LangGo:
		return strings.HasSuffix(base, "_test.go")
	case LangPython:
		if strings.HasPrefix(base, "test_") && strings.HasSuffix(base, ".py") {
			return true
		}
		if strings.HasSuffix(base, "_test.py") || base == "tests.py" || base == "conftest.py" {
			return true
		}
		return inTestDir && strings.HasSuffix(base, ".py")
	case LangTypeScript, LangTSX, LangJavaScript:
		for _, marker := range []string{".test.", ".spec.", "_test.", "_spec."} {
			if strings.Contains(base, marker) {
				return true
			}
		}
		return inTestDir
	case LangRust:
		if strings.HasSuffix(base, "_test.rs") || base == "tests.rs" {
			return true
		}
		return inTestDir && strings.HasSuffix(base, ".rs")
	default:
		return false
	}
}
