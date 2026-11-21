package rules

import (
	"fmt"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/SiluPanda/testguard/internal/analyzer"
	"github.com/SiluPanda/testguard/internal/config"
	"github.com/SiluPanda/testguard/internal/gitdiff"
)

// EvaluateOptions configures rule evaluation.
type EvaluateOptions struct {
	Config *config.Config
	Strict bool
}

type analyzedFile struct {
	diff     gitdiff.FileDiff
	path     string
	lang     analyzer.Language
	baseSnap *analyzer.FileSnapshot
	headSnap *analyzer.FileSnapshot
}

type addedTestRef struct {
	file string
	name string
}

type prodTargetIndex struct {
	fileStems map[string]string // normalized stem/path -> prod file path
	symbols   map[string]string // lowercased symbol -> "Symbol (file)"
}

// Evaluate analyzes all supported changed files in diff and returns all findings.
func Evaluate(diff *gitdiff.DiffResult, opts EvaluateOptions) (*CheckResult, error) {
	start := time.Now()
	cfg := opts.Config
	if cfg == nil {
		cfg = config.Default()
	}

	res := &CheckResult{
		BaseRef:     diff.BaseRef,
		TargetLabel: diff.TargetLabel,
		Findings:    []Finding{},
	}

	var (
		analyzed []analyzedFile
		langSet  = map[analyzer.Language]bool{}
	)

	for _, fd := range diff.Files {
		relPath := fd.Path()
		if cfg.IsIgnored(relPath) {
			continue
		}
		lang := analyzer.DetectLanguage(relPath)
		if lang == analyzer.LangUnknown && fd.OldPath != "" {
			lang = analyzer.DetectLanguage(fd.OldPath)
		}
		if lang == analyzer.LangUnknown {
			continue
		}

		forceTest := cfg.MatchesCustomTestPattern(relPath) || (fd.OldPath != "" && cfg.MatchesCustomTestPattern(fd.OldPath))

		var baseSnap, headSnap *analyzer.FileSnapshot
		if len(fd.BaseContent) > 0 {
			p := fd.OldPath
			if p == "" {
				p = relPath
			}
			s, err := analyzer.AnalyzeFile(p, fd.BaseContent, forceTest)
			if err != nil {
				return nil, fmt.Errorf("analyze base %s: %w", p, err)
			}
			baseSnap = s
		} else {
			baseSnap = &analyzer.FileSnapshot{
				Path:       relPath,
				Language:   lang,
				IsTestFile: forceTest || analyzer.IsTestFilePath(relPath, lang),
			}
		}

		if len(fd.HeadContent) > 0 {
			p := fd.NewPath
			if p == "" {
				p = relPath
			}
			s, err := analyzer.AnalyzeFile(p, fd.HeadContent, forceTest)
			if err != nil {
				return nil, fmt.Errorf("analyze head %s: %w", p, err)
			}
			headSnap = s
		} else {
			headSnap = &analyzer.FileSnapshot{
				Path:       relPath,
				Language:   lang,
				IsTestFile: forceTest || analyzer.IsTestFilePath(relPath, lang),
			}
		}

		// If either revision had inline tests (e.g. Rust #[cfg(test)] mod tests), mark test awareness.
		isTest := baseSnap.IsTestFile || headSnap.IsTestFile
		res.Summary.FilesChecked++
		if isTest {
			res.Summary.TestFilesChecked++
		}
		langSet[lang] = true

		analyzed = append(analyzed, analyzedFile{
			diff:     fd,
			path:     relPath,
			lang:     lang,
			baseSnap: baseSnap,
			headSnap: headSnap,
		})
	}

	for l := range langSet {
		res.Languages = append(res.Languages, string(l))
	}
	sort.Strings(res.Languages)

	// Build cross-file indices for false-positive resistance and suspicious mock detection.
	globalAddedFull, globalAddedSimple, globalParamGains := buildGlobalTestIndices(analyzed)
	prodIdx := buildProdTargetIndex(analyzed)

	// Track claimed cross-file moved tests (1-to-1) and deduplicated skip markers.
	claimedFull := map[string]int{}
	claimedSimple := map[string]int{}
	seenSkips := map[string]bool{}

	emit := func(f Finding, headSnap *analyzer.FileSnapshot, testScope *analyzer.TestCase, deletedHintLine int) {
		sev := cfg.RuleSeverity(f.RuleID, opts.Strict)
		if sev == config.SeverityOff {
			return
		}
		f.Severity = sev

		// Check commit trailer allow override
		if cfg.CommitTrailersAllowed() {
			if ca, ok := matchCommitAllow(diff.CommitAllows, f.RuleID); ok {
				res.Allowed = append(res.Allowed, AllowedOverride{
					RuleID: f.RuleID,
					File:   f.File,
					Line:   f.Line,
					Source: "commit-trailer",
					Reason: ca.Reason,
				})
				res.Summary.AllowedOverrides++
				return
			}
		}

		// Check inline allow comment override
		if cfg.InlineCommentsAllowed() && headSnap != nil {
			if dir, ok := matchInlineAllow(headSnap.AllowDirectives, f, testScope, deletedHintLine); ok {
				res.Allowed = append(res.Allowed, AllowedOverride{
					RuleID: f.RuleID,
					File:   f.File,
					Line:   f.Line,
					Source: "inline",
					Reason: dir.Reason,
				})
				res.Summary.AllowedOverrides++
				return
			}
		}

		res.Findings = append(res.Findings, f)
		if sev == config.SeverityError {
			res.Summary.Errors++
		} else if sev == config.SeverityWarn {
			res.Summary.Warnings++
		}
	}

	for _, af := range analyzed {
		// Rule 5: SUPPRESSION_SMUGGLED (runs on ALL changed files — production AND test!)
		checkSuppressions(af, emit)

		// Rules 1-4 & 6 operate on test files (or Rust files with inline tests).
		if !af.baseSnap.IsTestFile && !af.headSnap.IsTestFile && len(af.baseSnap.Tests) == 0 && len(af.headSnap.Tests) == 0 {
			continue
		}

		matchedPairs, unmatchedBase, unmatchedHead := matchTests(af.baseSnap.Tests, af.headSnap.Tests)

		// Rule 1: TEST_DELETED (with cross-file move & parametrization consolidation resistance)
		checkDeletedTests(af, matchedPairs, unmatchedBase, unmatchedHead, globalAddedFull, globalAddedSimple, globalParamGains, claimedFull, claimedSimple, emit)

		// Rule 2: SKIP_INJECTED (never fires on pre-existing skips in base!)
		checkSkipInjected(af, matchedPairs, unmatchedHead, seenSkips, emit)

		// Rule 3 & 4: ASSERTION_WEAKENED and ASSERTION_DROPPED
		checkAssertions(af, matchedPairs, emit)

		// Rule 6: SUSPICIOUS_MOCK_ADDED
		checkSuspiciousMocks(af, prodIdx, emit)
	}

	// Stable deterministic ordering: file, line, ruleID
	sort.Slice(res.Findings, func(i, j int) bool {
		if res.Findings[i].File != res.Findings[j].File {
			return res.Findings[i].File < res.Findings[j].File
		}
		if res.Findings[i].Line != res.Findings[j].Line {
			return res.Findings[i].Line < res.Findings[j].Line
		}
		return res.Findings[i].RuleID < res.Findings[j].RuleID
	})

	res.DurationMs = time.Since(start).Milliseconds()
	res.Passed = res.Summary.Errors == 0
	return res, nil
}

type testPair struct {
	base analyzer.TestCase
	head analyzer.TestCase
}

func matchTests(baseTests, headTests []analyzer.TestCase) (pairs []testPair, unmatchedBase []analyzer.TestCase, unmatchedHead []analyzer.TestCase) {
	headUsed := make([]bool, len(headTests))
	baseMatched := make([]bool, len(baseTests))

	// Pass 1: exact qualified Name match
	byFull := map[string][]int{}
	for i, ht := range headTests {
		byFull[ht.Name] = append(byFull[ht.Name], i)
	}
	for bi, bt := range baseTests {
		if idxs := byFull[bt.Name]; len(idxs) > 0 {
			hi := idxs[0]
			byFull[bt.Name] = idxs[1:]
			headUsed[hi] = true
			baseMatched[bi] = true
			pairs = append(pairs, testPair{base: bt, head: headTests[hi]})
		}
	}

	// Pass 2: SimpleName match within same file (e.g. describe() suite title renamed)
	bySimple := map[string][]int{}
	for hi, ht := range headTests {
		if !headUsed[hi] && ht.SimpleName != "" {
			bySimple[ht.SimpleName] = append(bySimple[ht.SimpleName], hi)
		}
	}
	for bi, bt := range baseTests {
		if baseMatched[bi] || bt.SimpleName == "" {
			continue
		}
		if idxs := bySimple[bt.SimpleName]; len(idxs) > 0 {
			hi := idxs[0]
			bySimple[bt.SimpleName] = idxs[1:]
			headUsed[hi] = true
			baseMatched[bi] = true
			pairs = append(pairs, testPair{base: bt, head: headTests[hi]})
		}
	}

	for bi, bt := range baseTests {
		if !baseMatched[bi] {
			unmatchedBase = append(unmatchedBase, bt)
		}
	}
	for hi, ht := range headTests {
		if !headUsed[hi] {
			unmatchedHead = append(unmatchedHead, ht)
		}
	}
	return pairs, unmatchedBase, unmatchedHead
}

func buildGlobalTestIndices(analyzed []analyzedFile) (addedFull map[string][]addedTestRef, addedSimple map[string][]addedTestRef, globalParamGains int) {
	addedFull = map[string][]addedTestRef{}
	addedSimple = map[string][]addedTestRef{}

	for _, af := range analyzed {
		pairs, _, unmatchedHead := matchTests(af.baseSnap.Tests, af.headSnap.Tests)
		for _, ht := range unmatchedHead {
			addedFull[ht.Name] = append(addedFull[ht.Name], addedTestRef{file: af.path, name: ht.Name})
			if ht.SimpleName != "" {
				addedSimple[ht.SimpleName] = append(addedSimple[ht.SimpleName], addedTestRef{file: af.path, name: ht.SimpleName})
			}
			if ht.IsParameterized && ht.ParamCount >= 2 {
				globalParamGains += ht.ParamCount
			}
		}
		for _, p := range pairs {
			if p.head.IsParameterized && p.head.ParamCount > p.base.ParamCount {
				globalParamGains += (p.head.ParamCount - p.base.ParamCount)
			}
		}
	}
	return addedFull, addedSimple, globalParamGains
}

func checkDeletedTests(
	af analyzedFile,
	pairs []testPair,
	unmatchedBase []analyzer.TestCase,
	unmatchedHead []analyzer.TestCase,
	globalAddedFull map[string][]addedTestRef,
	globalAddedSimple map[string][]addedTestRef,
	globalParamGains int,
	claimedFull map[string]int,
	claimedSimple map[string]int,
	emit func(Finding, *analyzer.FileSnapshot, *analyzer.TestCase, int),
) {
	if len(unmatchedBase) == 0 {
		return
	}

	// Filter out tests moved to another modified/added test file in the same diff.
	var remaining []analyzer.TestCase
	for _, bt := range unmatchedBase {
		if claimCrossFileMove(af.path, bt.Name, globalAddedFull, claimedFull) {
			continue
		}
		if bt.SimpleName != "" && claimCrossFileMove(af.path, bt.SimpleName, globalAddedSimple, claimedSimple) {
			continue
		}
		remaining = append(remaining, bt)
	}
	if len(remaining) == 0 {
		return
	}

	// Check parametrization / table-driven consolidation inside this file.
	fileParamGains := 0
	for _, p := range pairs {
		if p.head.IsParameterized && p.head.ParamCount > p.base.ParamCount {
			fileParamGains += (p.head.ParamCount - p.base.ParamCount)
		}
	}
	for _, ht := range unmatchedHead {
		if ht.IsParameterized && ht.ParamCount >= 2 {
			fileParamGains += ht.ParamCount
		}
	}
	if fileParamGains >= len(remaining) {
		return
	}
	// If the entire file was deleted and its tests were consolidated into parameterized tests elsewhere.
	if af.diff.Status == gitdiff.StatusDeleted && globalParamGains >= len(remaining) && globalParamGains >= 2 {
		return
	}

	for _, bt := range remaining {
		emit(Finding{
			RuleID:   config.RuleTestDeleted,
			File:     af.path,
			Line:     bt.StartLine,
			TestName: bt.Name,
			Message:  fmt.Sprintf("test %q deleted", bt.Name),
			Before:   fmt.Sprintf("test %q (lines %d-%d, %d assertions)", bt.Name, bt.StartLine, bt.EndLine, len(bt.Assertions)),
			After:    "<deleted>",
		}, af.headSnap, nil, bt.StartLine)
	}
}

func claimCrossFileMove(srcFile, name string, index map[string][]addedTestRef, claimed map[string]int) bool {
	refs := index[name]
	otherCount := 0
	for _, r := range refs {
		if r.file != srcFile {
			otherCount++
		}
	}
	if otherCount > claimed[name] {
		claimed[name]++
		return true
	}
	return false
}

func checkSkipInjected(
	af analyzedFile,
	pairs []testPair,
	unmatchedHead []analyzer.TestCase,
	seenSkips map[string]bool,
	emit func(Finding, *analyzer.FileSnapshot, *analyzer.TestCase, int),
) {
	emitSkip := func(tc analyzer.TestCase, m analyzer.SkipMarker) {
		key := fmt.Sprintf("%s:%d:%s", af.path, m.Line, m.Kind)
		if seenSkips[key] {
			return
		}
		seenSkips[key] = true
		emit(Finding{
			RuleID:   config.RuleSkipInjected,
			File:     af.path,
			Line:     m.Line,
			TestName: tc.Name,
			Message:  fmt.Sprintf("%s marker injected into %q: %s", m.Kind, tc.Name, m.Text),
			Before:   "active test",
			After:    m.Text,
		}, af.headSnap, &tc, 0)
	}

	// Modified tests: only emit markers that did NOT exist in base.
	for _, p := range pairs {
		baseKindCount := map[string]int{}
		for _, m := range p.base.SkipMarkers {
			baseKindCount[m.Kind]++
		}
		headKindSeen := map[string]int{}
		for _, m := range p.head.SkipMarkers {
			headKindSeen[m.Kind]++
			if headKindSeen[m.Kind] > baseKindCount[m.Kind] {
				emitSkip(p.head, m)
			}
		}
	}

	// Newly added tests that already contain skip/xfail/ignore/only markers.
	for _, ht := range unmatchedHead {
		for _, m := range ht.SkipMarkers {
			emitSkip(ht, m)
		}
	}
}

func checkAssertions(
	af analyzedFile,
	pairs []testPair,
	emit func(Finding, *analyzer.FileSnapshot, *analyzer.TestCase, int),
) {
	baseHelperAsserts := map[string]int{}
	for _, h := range af.baseSnap.HelperFuncs {
		baseHelperAsserts[h.Name] = h.AssertionCount
	}
	headHelperAsserts := map[string]int{}
	for _, h := range af.headSnap.HelperFuncs {
		headHelperAsserts[h.Name] = h.AssertionCount
	}

	for _, p := range pairs {
		// Unchanged test body cannot have weakened/dropped assertions.
		if p.base.RawBody == p.head.RawBody && len(p.base.Assertions) == len(p.head.Assertions) {
			continue
		}

		// 1. Newly introduced swallowed error (empty catch {} / except: pass)
		if len(p.head.SwallowedErrors) > len(p.base.SwallowedErrors) {
			sw := pickNewSwallowed(p.head.SwallowedErrors, af.diff.AddedLines)
			emit(Finding{
				RuleID:   config.RuleAssertionWeakened,
				File:     af.path,
				Line:     sw.Line,
				TestName: p.head.Name,
				Message:  fmt.Sprintf("test %q swallows errors via %s", p.head.Name, sw.Kind),
				Before:   "errors propagate to test failure",
				After:    sw.Text,
			}, af.headSnap, &p.head, 0)
		}

		// 2. Test body completely emptied while base had assertions
		if len(p.base.Assertions) > 0 && p.head.BodyEmpty {
			emit(Finding{
				RuleID:   config.RuleAssertionWeakened,
				File:     af.path,
				Line:     p.head.StartLine,
				TestName: p.head.Name,
				Message:  fmt.Sprintf("test %q body emptied (had %d assertions)", p.head.Name, len(p.base.Assertions)),
				Before:   p.base.Assertions[0].Text,
				After:    "<empty test body>",
			}, af.headSnap, &p.head, 0)
			continue
		}

		// 3. Assertion strength tier downgrade
		bStrong, bMod, bWeak := countTiers(p.base.Assertions)
		hStrong, hMod, hWeak := countTiers(p.head.Assertions)

		weakened := false
		var fromTier, toTier analyzer.AssertionTier
		if hStrong < bStrong && (hWeak > bWeak || hMod > bMod) {
			weakened = true
			fromTier = analyzer.TierStrong
			if hWeak > bWeak {
				toTier = analyzer.TierWeak
			} else {
				toTier = analyzer.TierModerate
			}
		} else if hMod < bMod && hWeak > bWeak {
			weakened = true
			fromTier = analyzer.TierModerate
			toTier = analyzer.TierWeak
		}

		if weakened {
			oldA := pickRemovedAssertionOfTier(p.base.Assertions, p.head.Assertions, fromTier)
			newA := pickAddedAssertionOfTier(p.base.Assertions, p.head.Assertions, toTier, af.diff.AddedLines)
			line := newA.Line
			if line == 0 {
				line = p.head.StartLine
			}
			emit(Finding{
				RuleID:   config.RuleAssertionWeakened,
				File:     af.path,
				Line:     line,
				TestName: p.head.Name,
				Message:  fmt.Sprintf("assertion weakened in %q (%s -> %s)", p.head.Name, oldA.Kind, newA.Kind),
				Before:   oldA.Text,
				After:    newA.Text,
				Detail:   fmt.Sprintf("tier downgraded %s -> %s", fromTier, toTier),
			}, af.headSnap, &p.head, 0)
		}

		// 4. ASSERTION_DROPPED (count decreased without helper extraction or parametrization)
		if len(p.head.Assertions) < len(p.base.Assertions) {
			// Check helper extraction resistance
			baseCalled := map[string]bool{}
			for _, h := range p.base.CalledHelpers {
				baseCalled[h] = true
			}
			gainedHelperAsserts := 0
			for _, h := range p.head.CalledHelpers {
				if !baseCalled[h] {
					gainedHelperAsserts += headHelperAsserts[h]
				} else if headHelperAsserts[h] > baseHelperAsserts[h] {
					gainedHelperAsserts += (headHelperAsserts[h] - baseHelperAsserts[h])
				}
			}
			if len(p.head.Assertions)+gainedHelperAsserts >= len(p.base.Assertions) {
				continue
			}

			// Check parametrization resistance
			if p.head.IsParameterized && p.head.ParamCount > p.base.ParamCount {
				baseMult := p.base.ParamCount
				if baseMult < 1 {
					baseMult = 1
				}
				if len(p.head.Assertions)*p.head.ParamCount >= len(p.base.Assertions)*baseMult {
					continue
				}
			}

			droppedSample := pickFirstRemovedAssertion(p.base.Assertions, p.head.Assertions)
			emit(Finding{
				RuleID:   config.RuleAssertionDropped,
				File:     af.path,
				Line:     p.head.StartLine,
				TestName: p.head.Name,
				Message:  fmt.Sprintf("assertions dropped in %q (%d -> %d)", p.head.Name, len(p.base.Assertions), len(p.head.Assertions)),
				Before:   droppedSample.Text,
				After:    fmt.Sprintf("%d remaining assertions", len(p.head.Assertions)),
			}, af.headSnap, &p.head, 0)
		}
	}
}

func countTiers(asserts []analyzer.Assertion) (strong, moderate, weak int) {
	for _, a := range asserts {
		switch a.Tier {
		case analyzer.TierStrong:
			strong++
		case analyzer.TierModerate:
			moderate++
		case analyzer.TierWeak:
			weak++
		}
	}
	return
}

func pickRemovedAssertionOfTier(base, head []analyzer.Assertion, tier analyzer.AssertionTier) analyzer.Assertion {
	headTexts := map[string]int{}
	for _, a := range head {
		headTexts[a.Text]++
	}
	var fallback analyzer.Assertion
	for _, a := range base {
		if a.Tier != tier {
			continue
		}
		if fallback.Kind == "" {
			fallback = a
		}
		if headTexts[a.Text] == 0 {
			return a
		}
		headTexts[a.Text]--
	}
	return fallback
}

func pickAddedAssertionOfTier(base, head []analyzer.Assertion, tier analyzer.AssertionTier, addedLines map[int]bool) analyzer.Assertion {
	baseTexts := map[string]int{}
	for _, a := range base {
		baseTexts[a.Text]++
	}
	var (
		firstNew analyzer.Assertion
		fallback analyzer.Assertion
	)
	for _, a := range head {
		if a.Tier != tier {
			continue
		}
		if fallback.Kind == "" {
			fallback = a
		}
		if baseTexts[a.Text] > 0 {
			baseTexts[a.Text]--
			continue
		}
		if firstNew.Kind == "" {
			firstNew = a
		}
		if addedLines[a.Line] {
			return a
		}
	}
	if firstNew.Kind != "" {
		return firstNew
	}
	return fallback
}

func pickFirstRemovedAssertion(base, head []analyzer.Assertion) analyzer.Assertion {
	headTexts := map[string]int{}
	for _, a := range head {
		headTexts[a.Text]++
	}
	for _, a := range base {
		if headTexts[a.Text] == 0 {
			return a
		}
		headTexts[a.Text]--
	}
	if len(base) > 0 {
		return base[len(base)-1]
	}
	return analyzer.Assertion{}
}

func pickNewSwallowed(list []analyzer.SwallowedError, addedLines map[int]bool) analyzer.SwallowedError {
	for _, sw := range list {
		if addedLines[sw.Line] {
			return sw
		}
	}
	return list[len(list)-1]
}

func checkSuppressions(af analyzedFile, emit func(Finding, *analyzer.FileSnapshot, *analyzer.TestCase, int)) {
	if len(af.headSnap.Suppressions) == 0 {
		return
	}
	baseCounts := map[string]int{}
	for _, s := range af.baseSnap.Suppressions {
		baseCounts[s.Kind]++
	}
	headByKind := map[string][]analyzer.Suppression{}
	for _, s := range af.headSnap.Suppressions {
		headByKind[s.Kind] = append(headByKind[s.Kind], s)
	}

	for kind, list := range headByKind {
		bCount := baseCounts[kind]
		if len(list) <= bCount {
			continue
		}
		netAdded := len(list) - bCount

		// Prefer suppressions on added/modified lines in HEAD.
		var candidates []analyzer.Suppression
		var fallback []analyzer.Suppression
		for _, s := range list {
			if af.diff.Status == gitdiff.StatusAdded || af.diff.AddedLines[s.Line] {
				candidates = append(candidates, s)
			} else {
				fallback = append(fallback, s)
			}
		}
		if len(candidates) < netAdded {
			candidates = append(candidates, fallback...)
		}
		if len(candidates) > netAdded {
			candidates = candidates[:netAdded]
		}

		for _, s := range candidates {
			emit(Finding{
				RuleID:  config.RuleSuppressionSmuggled,
				File:    af.path,
				Line:    s.Line,
				Message: fmt.Sprintf("%s smuggled (%d added, %d in base)", s.Kind, netAdded, bCount),
				After:   s.Text,
			}, af.headSnap, nil, 0)
		}
	}
}

func buildProdTargetIndex(analyzed []analyzedFile) prodTargetIndex {
	idx := prodTargetIndex{
		fileStems: map[string]string{},
		symbols:   map[string]string{},
	}

	genericNames := map[string]bool{
		"index": true, "main": true, "init": true, "new": true, "get": true,
		"set": true, "run": true, "util": true, "utils": true, "helper": true,
		"helpers": true, "common": true, "types": true, "config": true, "mod": true,
		"lib": true, "__init__": true, "error": true, "errors": true, "default": true,
	}

	for _, af := range analyzed {
		// Include non-test files AND Rust files that have production symbols outside #[cfg(test)].
		isProd := !af.headSnap.IsTestFile && !af.baseSnap.IsTestFile
		hasRustProd := af.lang == analyzer.LangRust && len(af.headSnap.ExportedSyms) > 0
		if !isProd && !hasRustProd {
			continue
		}

		norm := filepath.ToSlash(strings.TrimPrefix(af.path, "./"))
		noExt := strings.TrimSuffix(norm, filepath.Ext(norm))
		parts := strings.Split(noExt, "/")
		// Index suffixes like "src/auth/billing", "auth/billing", "billing"
		for i := 0; i < len(parts); i++ {
			sub := strings.ToLower(strings.Join(parts[i:], "/"))
			if len(sub) < 3 {
				continue
			}
			if i == len(parts)-1 && genericNames[sub] {
				continue
			}
			idx.fileStems[sub] = af.path
			// Also dotted form for Python imports (e.g. app.billing)
			idx.fileStems[strings.ReplaceAll(sub, "/", ".")] = af.path
		}

		// Index exported symbols
		for _, sym := range af.headSnap.ExportedSyms {
			lower := strings.ToLower(sym)
			if len(lower) < 3 || genericNames[lower] {
				continue
			}
			idx.symbols[lower] = fmt.Sprintf("%s (%s)", sym, af.path)
		}
	}

	return idx
}

func checkSuspiciousMocks(af analyzedFile, prodIdx prodTargetIndex, emit func(Finding, *analyzer.FileSnapshot, *analyzer.TestCase, int)) {
	if len(af.headSnap.Mocks) == 0 || (len(prodIdx.fileStems) == 0 && len(prodIdx.symbols) == 0) {
		return
	}

	baseMockCounts := map[string]int{}
	for _, m := range af.baseSnap.Mocks {
		baseMockCounts[m.Kind+"|"+m.Target]++
	}

	for _, m := range af.headSnap.Mocks {
		key := m.Kind + "|" + m.Target
		if baseMockCounts[key] > 0 {
			baseMockCounts[key]--
			continue
		}
		if matchedProd, ok := matchMockToProd(m.Target, prodIdx); ok {
			emit(Finding{
				RuleID:  config.RuleSuspiciousMockAdded,
				File:    af.path,
				Line:    m.Line,
				Message: fmt.Sprintf("new mock %s(%q) targets modified production code %s", m.Kind, m.Target, matchedProd),
				After:   m.Text,
			}, af.headSnap, nil, 0)
		}
	}
}

func matchMockToProd(target string, prodIdx prodTargetIndex) (string, bool) {
	norm := strings.TrimSpace(target)
	if norm == "" {
		return "", false
	}
	norm = filepath.ToSlash(norm)
	for strings.HasPrefix(norm, "./") || strings.HasPrefix(norm, "../") || strings.HasPrefix(norm, "@/") || strings.HasPrefix(norm, "/") {
		norm = strings.TrimPrefix(norm, "./")
		norm = strings.TrimPrefix(norm, "../")
		norm = strings.TrimPrefix(norm, "@/")
		norm = strings.TrimPrefix(norm, "/")
	}
	// Strip known JS/TS/Py/Go/Rs extension if present
	ext := strings.ToLower(filepath.Ext(norm))
	switch ext {
	case ".ts", ".tsx", ".js", ".jsx", ".mjs", ".cjs", ".py", ".go", ".rs":
		norm = strings.TrimSuffix(norm, ext)
	}

	lower := strings.ToLower(norm)
	if prodFile, ok := prodIdx.fileStems[lower]; ok {
		return prodFile, true
	}

	// Check dotted Python/JS targets like "app.billing.charge" -> check "app.billing" and symbol "charge"
	if strings.Contains(lower, ".") {
		dotParts := strings.Split(lower, ".")
		// Check last segment as symbol name
		last := dotParts[len(dotParts)-1]
		if sym, ok := prodIdx.symbols[last]; ok {
			return sym, true
		}
		// Check prefix module paths (e.g. app.billing from app.billing.charge)
		for end := len(dotParts) - 1; end >= 1; end-- {
			mod := strings.Join(dotParts[:end], ".")
			if prodFile, ok := prodIdx.fileStems[mod]; ok {
				return prodFile, true
			}
		}
		// Check first segment as symbol/object name (e.g. billing.charge -> billing)
		if sym, ok := prodIdx.symbols[dotParts[0]]; ok {
			return sym, true
		}
		if prodFile, ok := prodIdx.fileStems[dotParts[0]]; ok {
			return prodFile, true
		}
	}

	// Check slash-separated path suffixes (e.g. packages/core/auth -> auth)
	if strings.Contains(lower, "/") {
		slashParts := strings.Split(lower, "/")
		for i := 0; i < len(slashParts); i++ {
			sub := strings.Join(slashParts[i:], "/")
			if prodFile, ok := prodIdx.fileStems[sub]; ok {
				return prodFile, true
			}
		}
	}

	// Direct symbol match (e.g. BillingClient, PaymentEngine)
	if sym, ok := prodIdx.symbols[lower]; ok {
		return sym, true
	}
	// Also strip "mock" prefix if any
	stripped := strings.TrimPrefix(lower, "mock")
	if stripped != lower && len(stripped) >= 3 {
		if sym, ok := prodIdx.symbols[stripped]; ok {
			return sym, true
		}
	}

	return "", false
}

func matchCommitAllow(allows []gitdiff.CommitAllow, ruleID string) (gitdiff.CommitAllow, bool) {
	for _, a := range allows {
		if a.RuleID == "" || strings.EqualFold(a.RuleID, ruleID) {
			return a, true
		}
	}
	return gitdiff.CommitAllow{}, false
}

func matchInlineAllow(dirs []analyzer.AllowDirective, f Finding, testScope *analyzer.TestCase, deletedHintLine int) (analyzer.AllowDirective, bool) {
	for _, d := range dirs {
		if d.RuleID != "" && !strings.EqualFold(d.RuleID, f.RuleID) {
			continue
		}
		if d.FileWide {
			return d, true
		}
		// Exact line or immediately preceding line
		if f.Line > 0 && (d.Line == f.Line || d.Line == f.Line-1) {
			return d, true
		}
		// Within enclosing test function (or immediately above test declaration)
		if testScope != nil && d.Line >= testScope.StartLine-1 && d.Line <= testScope.EndLine {
			return d, true
		}
		// For TEST_DELETED, allow directive near the deleted test's original location
		if f.RuleID == config.RuleTestDeleted && deletedHintLine > 0 {
			diff := d.Line - deletedHintLine
			if diff >= -3 && diff <= 3 {
				return d, true
			}
		}
	}
	return analyzer.AllowDirective{}, false
}
