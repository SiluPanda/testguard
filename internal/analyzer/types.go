package analyzer

// Language identifies a supported programming language.
type Language string

const (
	LangUnknown    Language = ""
	LangTypeScript Language = "typescript"
	LangTSX        Language = "tsx"
	LangJavaScript Language = "javascript"
	LangPython     Language = "python"
	LangGo         Language = "go"
	LangRust       Language = "rust"
)

// AssertionTier represents the verification strength of a test assertion.
type AssertionTier int

const (
	// TierWeak represents tautological or bare truthiness assertions
	// (e.g., toBeTruthy, toBeDefined, assert True, assert x, assert!(true)).
	TierWeak AssertionTier = 1
	// TierModerate represents structural, containment, exception, or inequality checks
	// (e.g., toContain, toThrow, assertIn, assertRaises, assert_ne!, strings.Contains, < > !=).
	TierModerate AssertionTier = 2
	// TierStrong represents exact equality or deep structural assertions
	// (e.g., toStrictEqual, toEqual, toBe, assertEqual, assert ==, assert.Equal, reflect.DeepEqual, assert_eq!).
	TierStrong AssertionTier = 3
)

func (t AssertionTier) String() string {
	switch t {
	case TierStrong:
		return "strong"
	case TierModerate:
		return "moderate"
	case TierWeak:
		return "weak"
	default:
		return "unknown"
	}
}

// FileSnapshot is the structured AST extraction of a single source or test file version.
type FileSnapshot struct {
	Path            string
	Language        Language
	IsTestFile      bool
	Tests           []TestCase
	HelperFuncs     []HelperFunc
	Mocks           []MockCall
	Suppressions    []Suppression
	ExportedSyms    []string
	AllowDirectives []AllowDirective
	ParseErrors     int
}

// TestCase describes a single extracted test function/case from an AST.
type TestCase struct {
	Name            string
	SimpleName      string
	StartLine       int
	EndLine         int
	Language        Language
	Skipped         bool
	SkipMarkers     []SkipMarker
	ParamCount      int
	IsParameterized bool
	RawBody         string
	Assertions      []Assertion
	SwallowedErrors []SwallowedError
	CalledHelpers   []string
	BodyEmpty       bool
}

// SkipMarker describes a skip, xfail, ignore, todo, or only marker attached to a test or suite.
type SkipMarker struct {
	Kind string // "skip", "xfail", "ignore", "only", "todo"
	Text string // e.g., "@pytest.mark.xfail", "it.skip", "t.Skip()", "#[ignore]"
	Line int
}

// Assertion describes an assertion statement or matcher expression inside a test.
type Assertion struct {
	Kind string        // Normalized matcher/operator name, e.g., "toStrictEqual", "assert ==", "assert_eq!"
	Tier AssertionTier // Strength tier (1=weak, 2=moderate, 3=strong)
	Line int
	Text string // Compact source snippet
}

// SwallowedError describes an empty catch/except block inside a test that silences failures.
type SwallowedError struct {
	Kind string // "empty_catch", "empty_except"
	Line int
	Text string
}

// HelperFunc tracks non-test functions in a test file that contain assertions (for helper-extraction detection).
type HelperFunc struct {
	Name           string
	StartLine      int
	EndLine        int
	AssertionCount int
}

// MockCall describes a mock, patch, spy, or stub call in a test file.
type MockCall struct {
	Kind   string // e.g., "jest.mock", "vi.mock", "vi.spyOn", "patch", "monkeypatch.setattr", "gomock", "mockall"
	Target string // Normalized target module/symbol
	Line   int
	Text   string
}

// Suppression describes a linter, typechecker, or coverage suppression pragma.
type Suppression struct {
	Kind string // e.g., "@ts-ignore", "eslint-disable", "type: ignore", "noqa", "nolint", "#[allow(...)]"
	Line int
	Text string
}

// AllowDirective describes an inline `testguard:allow <reason>` comment.
type AllowDirective struct {
	Line     int
	RuleID   string // Optional rule ID (empty = applies to any rule)
	Reason   string
	FileWide bool // true for `testguard:allow-file <reason>`
}
