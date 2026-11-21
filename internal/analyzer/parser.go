package analyzer

import (
	"fmt"
	"strings"
	"sync"

	"github.com/odvcencio/gotreesitter"
	golang "github.com/odvcencio/gotreesitter/grammars/go"
	"github.com/odvcencio/gotreesitter/grammars/javascript"
	"github.com/odvcencio/gotreesitter/grammars/python"
	"github.com/odvcencio/gotreesitter/grammars/rust"
	"github.com/odvcencio/gotreesitter/grammars/tsx"
	"github.com/odvcencio/gotreesitter/grammars/typescript"
)

var (
	poolsMu sync.RWMutex
	pools   = map[Language]*gotreesitter.ParserPool{}
)

// languageFor returns the gotreesitter.Language for a supported Language enum.
func languageFor(lang Language) *gotreesitter.Language {
	switch lang {
	case LangTypeScript:
		return typescript.Language()
	case LangTSX:
		return tsx.Language()
	case LangJavaScript:
		return javascript.Language()
	case LangPython:
		return python.Language()
	case LangGo:
		return golang.Language()
	case LangRust:
		return rust.Language()
	default:
		return nil
	}
}

func poolFor(lang Language) *gotreesitter.ParserPool {
	poolsMu.RLock()
	p, ok := pools[lang]
	poolsMu.RUnlock()
	if ok {
		return p
	}
	poolsMu.Lock()
	defer poolsMu.Unlock()
	if p, ok = pools[lang]; ok {
		return p
	}
	tsLang := languageFor(lang)
	if tsLang == nil {
		return nil
	}
	p = gotreesitter.NewParserPool(tsLang)
	pools[lang] = p
	return p
}

// Parse parses source bytes for a supported language and invokes fn with the tree and language,
// guaranteeing tree.Release() is always called.
func Parse(lang Language, src []byte, fn func(tree *gotreesitter.Tree, tsLang *gotreesitter.Language) error) error {
	tsLang := languageFor(lang)
	if tsLang == nil {
		return fmt.Errorf("unsupported language: %q", lang)
	}
	pool := poolFor(lang)
	tree, err := pool.Parse(src)
	if err != nil {
		return fmt.Errorf("parse %s: %w", lang, err)
	}
	if tree == nil {
		return fmt.Errorf("parse %s: nil tree", lang)
	}
	defer tree.Release()
	return fn(tree, tsLang)
}

// AnalyzeFile parses src with gotreesitter and extracts a FileSnapshot.
// If forceTestFile is true (e.g. from user config test_patterns), the file is treated as a test file.
func AnalyzeFile(path string, src []byte, forceTestFile bool) (*FileSnapshot, error) {
	lang := DetectLanguage(path)
	snap := &FileSnapshot{
		Path:       path,
		Language:   lang,
		IsTestFile: forceTestFile || IsTestFilePath(path, lang),
	}
	if lang == LangUnknown || len(src) == 0 {
		return snap, nil
	}

	err := Parse(lang, src, func(tree *gotreesitter.Tree, tsLang *gotreesitter.Language) error {
		root := tree.RootNode()
		if root == nil {
			return nil
		}
		if root.HasError() {
			snap.ParseErrors = countErrorNodes(root)
		}

		// Extract suppressions & inline allow directives from AST comments/attributes across ALL files.
		extractDirectivesAndSuppressions(root, src, tsLang, lang, snap)

		switch lang {
		case LangTypeScript, LangTSX, LangJavaScript:
			analyzeJSTS(root, src, tsLang, snap)
		case LangPython:
			analyzePython(root, src, tsLang, snap)
		case LangGo:
			analyzeGo(root, src, tsLang, snap)
		case LangRust:
			analyzeRust(root, src, tsLang, snap)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return snap, nil
}

func countErrorNodes(root *gotreesitter.Node) int {
	n := 0
	gotreesitter.Walk(root, func(node *gotreesitter.Node, _ int) gotreesitter.WalkAction {
		if node.IsError() || node.IsMissing() {
			n++
		}
		return gotreesitter.WalkContinue
	})
	return n
}

func nodeLine(n *gotreesitter.Node) int {
	return int(n.StartPoint().Row) + 1
}

func nodeEndLine(n *gotreesitter.Node) int {
	return int(n.EndPoint().Row) + 1
}

func compactSnippet(s string) string {
	s = strings.TrimSpace(s)
	s = strings.ReplaceAll(s, "\r\n", "\n")
	if idx := strings.IndexByte(s, '\n'); idx >= 0 {
		first := strings.TrimSpace(s[:idx])
		if len(s) > idx+1 {
			s = first + " ..."
		} else {
			s = first
		}
	}
	s = strings.Join(strings.Fields(s), " ")
	if len(s) > 120 {
		return s[:117] + "..."
	}
	return s
}

func unquoteString(s string) string {
	s = strings.TrimSpace(s)
	if len(s) < 2 {
		return s
	}
	// Handle Python prefixes like r"...", b"...", f"..."
	for len(s) >= 3 && (s[0] == 'r' || s[0] == 'R' || s[0] == 'b' || s[0] == 'B' || s[0] == 'f' || s[0] == 'F' || s[0] == 'u' || s[0] == 'U') && (s[1] == '"' || s[1] == '\'') {
		s = s[1:]
	}
	if len(s) >= 6 && (strings.HasPrefix(s, `"""`) && strings.HasSuffix(s, `"""`) || strings.HasPrefix(s, `'''`) && strings.HasSuffix(s, `'''`)) {
		return s[3 : len(s)-3]
	}
	if (s[0] == '"' && s[len(s)-1] == '"') ||
		(s[0] == '\'' && s[len(s)-1] == '\'') ||
		(s[0] == '`' && s[len(s)-1] == '`') {
		return s[1 : len(s)-1]
	}
	return s
}
