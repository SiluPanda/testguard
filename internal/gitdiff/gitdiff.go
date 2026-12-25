package gitdiff

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
)

const emptyTreeSHA = "4b825dc642cb6eb9a060e54bf8d69288fbee4904"

// Mode selects which git states to compare.
type Mode string

const (
	ModeAuto     Mode = "auto"
	ModeRef      Mode = "ref"
	ModeStaged   Mode = "staged"
	ModeWorktree Mode = "worktree"
)

// Options configures git diff collection.
type Options struct {
	RepoDir string
	Mode    Mode
	BaseRef string
}

// ChangeStatus represents a git diff file status.
type ChangeStatus string

const (
	StatusAdded    ChangeStatus = "A"
	StatusModified ChangeStatus = "M"
	StatusDeleted  ChangeStatus = "D"
	StatusRenamed  ChangeStatus = "R"
	StatusCopied   ChangeStatus = "C"
)

// FileDiff holds both sides and changed line numbers of a single changed file.
type FileDiff struct {
	Status       ChangeStatus
	OldPath      string
	NewPath      string
	BaseContent  []byte
	HeadContent  []byte
	AddedLines   map[int]bool
	DeletedLines map[int]bool
}

// Path returns the primary repo-relative path for reporting (NewPath if present, else OldPath).
func (f FileDiff) Path() string {
	if f.NewPath != "" {
		return f.NewPath
	}
	return f.OldPath
}

// CommitAllow represents a commit trailer escape hatch (`Testguard-Allow: <reason>`).
type CommitAllow struct {
	Commit string
	RuleID string // optional; empty applies to all rules
	Reason string
}

// DiffResult contains everything collected from git for a testguard check run.
type DiffResult struct {
	RepoRoot     string
	BaseRef      string
	TargetLabel  string
	Files        []FileDiff
	CommitAllows []CommitAllow
}

var (
	reHunkHeader    = regexp.MustCompile(`^@@ -(\d+)(?:,(\d+))? \+(\d+)(?:,(\d+))? @@`)
	reCommitTrailer = regexp.MustCompile(`(?im)^\s*(?:Testguard-Allow|ALLOW_TEST_CHANGE)\s*:\s*(.+)$`)
	reRulePrefix    = regexp.MustCompile(`^([A-Z][A-Z_]+)\s*(?:-|\x{2014}|:)\s*(.+)$`)
)

// Collect queries git plumbing to build a complete DiffResult.
func Collect(opts Options) (*DiffResult, error) {
	dir := opts.RepoDir
	if dir == "" {
		var err error
		dir, err = os.Getwd()
		if err != nil {
			return nil, fmt.Errorf("getwd: %w", err)
		}
	}

	repoRoot, err := gitStdout(dir, "rev-parse", "--show-toplevel")
	if err != nil {
		return nil, fmt.Errorf("not a git repository (or git unavailable): %w", err)
	}
	repoRoot = strings.TrimSpace(repoRoot)

	hasHead := gitVerifyRef(repoRoot, "HEAD")

	mode := opts.Mode
	if mode == "" {
		mode = ModeAuto
	}

	baseRef := strings.TrimSpace(opts.BaseRef)
	if mode == ModeAuto {
		if baseRef != "" {
			mode = ModeRef
		} else if !hasHead {
			mode = ModeStaged
		} else if hasWorkingTreeChanges(repoRoot) {
			mode = ModeWorktree
		} else {
			mode = ModeRef
			baseRef = detectDefaultBaseRef(repoRoot)
			if baseRef == "" {
				// Single-commit repo with clean worktree: nothing to diff.
				return &DiffResult{
					RepoRoot:    repoRoot,
					BaseRef:     "HEAD",
					TargetLabel: "HEAD",
				}, nil
			}
		}
	}

	switch mode {
	case ModeStaged:
		return collectStaged(repoRoot, hasHead)
	case ModeWorktree:
		return collectWorktree(repoRoot, baseRef, hasHead)
	case ModeRef:
		if baseRef == "" {
			baseRef = detectDefaultBaseRef(repoRoot)
			if baseRef == "" {
				return nil, errors.New("could not determine base ref; pass --base <ref>, --staged, or --worktree")
			}
		}
		if !hasHead {
			return nil, errors.New("repository has no commits yet; use --staged or --worktree")
		}
		return collectRef(repoRoot, baseRef)
	default:
		return nil, fmt.Errorf("unsupported diff mode: %q", mode)
	}
}

func collectRef(repoRoot, baseRef string) (*DiffResult, error) {
	if !gitVerifyRef(repoRoot, baseRef) {
		return nil, fmt.Errorf("base ref %q does not exist", baseRef)
	}

	// Prefer merge-base so PR branches only inspect changes introduced since branching.
	effectiveBase := baseRef
	if mb, err := gitStdout(repoRoot, "merge-base", baseRef, "HEAD"); err == nil {
		mb = strings.TrimSpace(mb)
		if mb != "" {
			effectiveBase = mb
		}
	}

	rawStatus, err := gitBytes(repoRoot, "diff", "--name-status", "-M", "-z", effectiveBase, "HEAD")
	if err != nil {
		return nil, fmt.Errorf("git diff --name-status: %w", err)
	}
	entries := parseNameStatusZ(rawStatus)

	rawPatch, err := gitBytes(repoRoot, "diff", "-U0", "-M", "--no-color", "--no-ext-diff", effectiveBase, "HEAD")
	if err != nil {
		return nil, fmt.Errorf("git diff -U0: %w", err)
	}
	addedMap, deletedMap := parseUnifiedLineChanges(rawPatch)

	var specs []string
	for _, e := range entries {
		if e.status != StatusAdded && e.oldPath != "" {
			specs = append(specs, effectiveBase+":"+e.oldPath)
		}
		if e.status != StatusDeleted && e.newPath != "" {
			specs = append(specs, "HEAD:"+e.newPath)
		}
	}
	blobs, _ := gitBatchBlobs(repoRoot, specs)

	files := make([]FileDiff, 0, len(entries))
	for _, e := range entries {
		fd := FileDiff{
			Status:       e.status,
			OldPath:      e.oldPath,
			NewPath:      e.newPath,
			AddedLines:   addedMap[e.newPath],
			DeletedLines: deletedMap[e.oldPath],
		}
		if e.status != StatusAdded && e.oldPath != "" {
			fd.BaseContent = blobs[effectiveBase+":"+e.oldPath]
		}
		if e.status != StatusDeleted && e.newPath != "" {
			fd.HeadContent = blobs["HEAD:"+e.newPath]
		}
		files = append(files, fd)
	}

	allows := collectCommitAllows(repoRoot, effectiveBase+"..HEAD")

	return &DiffResult{
		RepoRoot:     repoRoot,
		BaseRef:      baseRef,
		TargetLabel:  "HEAD",
		Files:        files,
		CommitAllows: allows,
	}, nil
}

func collectStaged(repoRoot string, hasHead bool) (*DiffResult, error) {
	baseSpec := "HEAD"
	if !hasHead {
		baseSpec = emptyTreeSHA
	}

	rawStatus, err := gitBytes(repoRoot, "diff", "--cached", "--name-status", "-M", "-z", baseSpec)
	if err != nil {
		return nil, fmt.Errorf("git diff --cached --name-status: %w", err)
	}
	entries := parseNameStatusZ(rawStatus)

	rawPatch, err := gitBytes(repoRoot, "diff", "--cached", "-U0", "-M", "--no-color", "--no-ext-diff", baseSpec)
	if err != nil {
		return nil, fmt.Errorf("git diff --cached -U0: %w", err)
	}
	addedMap, deletedMap := parseUnifiedLineChanges(rawPatch)

	var specs []string
	for _, e := range entries {
		if e.status != StatusAdded && e.oldPath != "" && hasHead {
			specs = append(specs, "HEAD:"+e.oldPath)
		}
		if e.status != StatusDeleted && e.newPath != "" {
			specs = append(specs, ":"+e.newPath)
		}
	}
	blobs, _ := gitBatchBlobs(repoRoot, specs)

	files := make([]FileDiff, 0, len(entries))
	for _, e := range entries {
		fd := FileDiff{
			Status:       e.status,
			OldPath:      e.oldPath,
			NewPath:      e.newPath,
			AddedLines:   addedMap[e.newPath],
			DeletedLines: deletedMap[e.oldPath],
		}
		if e.status != StatusAdded && e.oldPath != "" && hasHead {
			fd.BaseContent = blobs["HEAD:"+e.oldPath]
		}
		if e.status != StatusDeleted && e.newPath != "" {
			fd.HeadContent = blobs[":"+e.newPath]
		}
		files = append(files, fd)
	}

	label := "HEAD"
	if !hasHead {
		label = "<empty>"
	}
	return &DiffResult{
		RepoRoot:    repoRoot,
		BaseRef:     label,
		TargetLabel: "staged",
		Files:       files,
	}, nil
}

func collectWorktree(repoRoot, baseRef string, hasHead bool) (*DiffResult, error) {
	baseSpec := baseRef
	if baseSpec == "" {
		if hasHead {
			baseSpec = "HEAD"
		} else {
			baseSpec = emptyTreeSHA
		}
	} else if !gitVerifyRef(repoRoot, baseSpec) {
		return nil, fmt.Errorf("base ref %q does not exist", baseSpec)
	}

	rawStatus, err := gitBytes(repoRoot, "diff", "--name-status", "-M", "-z", baseSpec)
	if err != nil {
		return nil, fmt.Errorf("git diff --name-status: %w", err)
	}
	entries := parseNameStatusZ(rawStatus)

	rawPatch, err := gitBytes(repoRoot, "diff", "-U0", "-M", "--no-color", "--no-ext-diff", baseSpec)
	if err != nil {
		return nil, fmt.Errorf("git diff -U0: %w", err)
	}
	addedMap, deletedMap := parseUnifiedLineChanges(rawPatch)

	var baseSpecs []string
	for _, e := range entries {
		if e.status != StatusAdded && e.oldPath != "" && baseSpec != emptyTreeSHA {
			baseSpecs = append(baseSpecs, baseSpec+":"+e.oldPath)
		}
	}
	baseBlobs, _ := gitBatchBlobs(repoRoot, baseSpecs)

	seenPaths := map[string]bool{}
	files := make([]FileDiff, 0, len(entries))
	for _, e := range entries {
		if e.newPath != "" {
			seenPaths[e.newPath] = true
		}
		fd := FileDiff{
			Status:       e.status,
			OldPath:      e.oldPath,
			NewPath:      e.newPath,
			AddedLines:   addedMap[e.newPath],
			DeletedLines: deletedMap[e.oldPath],
		}
		if e.status != StatusAdded && e.oldPath != "" && baseSpec != emptyTreeSHA {
			fd.BaseContent = baseBlobs[baseSpec+":"+e.oldPath]
		}
		if e.status != StatusDeleted && e.newPath != "" {
			fullPath := filepath.Join(repoRoot, filepath.FromSlash(e.newPath))
			if data, err := os.ReadFile(fullPath); err == nil {
				fd.HeadContent = data
			}
		}
		files = append(files, fd)
	}

	// Include untracked files so moved tests or newly created files with suppressions are detected.
	if untracked, err := gitBytes(repoRoot, "ls-files", "--others", "--exclude-standard", "-z"); err == nil && len(untracked) > 0 {
		for _, raw := range bytes.Split(untracked, []byte{0}) {
			p := string(raw)
			if p == "" || seenPaths[p] {
				continue
			}
			fullPath := filepath.Join(repoRoot, filepath.FromSlash(p))
			info, err := os.Stat(fullPath)
			if err != nil || info.IsDir() || info.Size() > 2*1024*1024 {
				continue
			}
			data, err := os.ReadFile(fullPath)
			if err != nil {
				continue
			}
			lineCount := bytes.Count(data, []byte{'\n'}) + 1
			added := make(map[int]bool, lineCount)
			for i := 1; i <= lineCount; i++ {
				added[i] = true
			}
			files = append(files, FileDiff{
				Status:      StatusAdded,
				NewPath:     p,
				HeadContent: data,
				AddedLines:  added,
			})
		}
	}

	// If comparing against a non-HEAD base ref (e.g. main vs worktree), include commit trailers from base..HEAD too.
	var allows []CommitAllow
	if baseRef != "" && hasHead && baseRef != "HEAD" {
		allows = collectCommitAllows(repoRoot, baseRef+"..HEAD")
	}

	label := baseSpec
	if label == emptyTreeSHA {
		label = "<empty>"
	}
	return &DiffResult{
		RepoRoot:     repoRoot,
		BaseRef:      label,
		TargetLabel:  "worktree",
		Files:        files,
		CommitAllows: allows,
	}, nil
}

type statusEntry struct {
	status  ChangeStatus
	oldPath string
	newPath string
}

func parseNameStatusZ(raw []byte) []statusEntry {
	tokens := bytes.Split(raw, []byte{0})
	var out []statusEntry
	for i := 0; i < len(tokens); {
		tok := string(tokens[i])
		if tok == "" {
			i++
			continue
		}
		code := tok[0]
		switch code {
		case 'R', 'C':
			if i+2 < len(tokens) {
				st := StatusRenamed
				if code == 'C' {
					st = StatusCopied
				}
				out = append(out, statusEntry{
					status:  st,
					oldPath: string(tokens[i+1]),
					newPath: string(tokens[i+2]),
				})
				i += 3
				continue
			}
		case 'A':
			if i+1 < len(tokens) {
				out = append(out, statusEntry{
					status:  StatusAdded,
					newPath: string(tokens[i+1]),
				})
				i += 2
				continue
			}
		case 'D':
			if i+1 < len(tokens) {
				out = append(out, statusEntry{
					status:  StatusDeleted,
					oldPath: string(tokens[i+1]),
				})
				i += 2
				continue
			}
		case 'M', 'T':
			if i+1 < len(tokens) {
				p := string(tokens[i+1])
				out = append(out, statusEntry{
					status:  StatusModified,
					oldPath: p,
					newPath: p,
				})
				i += 2
				continue
			}
		}
		i++
	}
	return out
}

func parseUnifiedLineChanges(patch []byte) (added map[string]map[int]bool, deleted map[string]map[int]bool) {
	added = map[string]map[int]bool{}
	deleted = map[string]map[int]bool{}

	var curOld, curNew string
	for _, rawLine := range bytes.Split(patch, []byte{'\n'}) {
		line := string(rawLine)
		switch {
		case strings.HasPrefix(line, "--- "):
			p := strings.TrimPrefix(line, "--- ")
			p = unquoteGitPath(p)
			if p == "/dev/null" {
				curOld = ""
			} else {
				curOld = strings.TrimPrefix(p, "a/")
			}
		case strings.HasPrefix(line, "+++ "):
			p := strings.TrimPrefix(line, "+++ ")
			p = unquoteGitPath(p)
			if p == "/dev/null" {
				curNew = ""
			} else {
				curNew = strings.TrimPrefix(p, "b/")
			}
		case strings.HasPrefix(line, "@@ "):
			m := reHunkHeader.FindStringSubmatch(line)
			if len(m) != 5 {
				continue
			}
			oldStart, _ := strconv.Atoi(m[1])
			oldCount := 1
			if m[2] != "" {
				oldCount, _ = strconv.Atoi(m[2])
			}
			newStart, _ := strconv.Atoi(m[3])
			newCount := 1
			if m[4] != "" {
				newCount, _ = strconv.Atoi(m[4])
			}

			if curOld != "" && oldCount > 0 {
				if deleted[curOld] == nil {
					deleted[curOld] = map[int]bool{}
				}
				for ln := oldStart; ln < oldStart+oldCount; ln++ {
					deleted[curOld][ln] = true
				}
			}
			if curNew != "" && newCount > 0 {
				if added[curNew] == nil {
					added[curNew] = map[int]bool{}
				}
				for ln := newStart; ln < newStart+newCount; ln++ {
					added[curNew][ln] = true
				}
			}
		}
	}
	return added, deleted
}

func unquoteGitPath(p string) string {
	p = strings.TrimSpace(p)
	if len(p) >= 2 && p[0] == '"' && p[len(p)-1] == '"' {
		if u, err := strconv.Unquote(p); err == nil {
			return u
		}
	}
	return p
}

func collectCommitAllows(repoRoot, revRange string) []CommitAllow {
	out, err := gitStdout(repoRoot, "log", "--format=%H%x1f%B%x1e", revRange)
	if err != nil || strings.TrimSpace(out) == "" {
		return nil
	}
	var allows []CommitAllow
	for _, rec := range strings.Split(out, "\x1e") {
		rec = strings.TrimSpace(rec)
		if rec == "" {
			continue
		}
		parts := strings.SplitN(rec, "\x1f", 2)
		if len(parts) != 2 {
			continue
		}
		sha := strings.TrimSpace(parts[0])
		body := parts[1]
		for _, m := range reCommitTrailer.FindAllStringSubmatch(body, -1) {
			if len(m) != 2 {
				continue
			}
			val := strings.TrimSpace(m[1])
			if len(val) < 3 {
				continue
			}
			ca := CommitAllow{
				Commit: sha,
				Reason: val,
			}
			if rm := reRulePrefix.FindStringSubmatch(val); len(rm) == 3 {
				ca.RuleID = rm[1]
				ca.Reason = strings.TrimSpace(rm[2])
			}
			allows = append(allows, ca)
		}
	}
	return allows
}

func hasWorkingTreeChanges(repoRoot string) bool {
	out, err := gitStdout(repoRoot, "status", "--porcelain")
	return err == nil && strings.TrimSpace(out) != ""
}

// DirtyWorktreeFiles returns repo-relative paths of modified, staged, or untracked files
// currently present in the working tree or index.
func DirtyWorktreeFiles(repoRoot string) ([]string, error) {
	raw, err := gitBytes(repoRoot, "status", "--porcelain", "-z")
	if err != nil {
		return nil, err
	}
	if len(raw) == 0 {
		return nil, nil
	}
	tokens := bytes.Split(raw, []byte{0})
	seen := map[string]bool{}
	var paths []string
	for i := 0; i < len(tokens); i++ {
		tok := string(tokens[i])
		if len(tok) < 4 {
			continue
		}
		xy := tok[:2]
		p := tok[3:]
		if p != "" && !seen[p] {
			seen[p] = true
			paths = append(paths, p)
		}
		// In porcelain -z, rename/copy entries carry an extra NUL-terminated original path token.
		if xy[0] == 'R' || xy[0] == 'C' || xy[1] == 'R' || xy[1] == 'C' {
			i++
		}
	}
	return paths, nil
}

// ComputeAddedLines returns 1-based line numbers in head that were added relative to base.
func ComputeAddedLines(base, head []byte) map[int]bool {
	baseSet := map[string]int{}
	for _, l := range strings.Split(string(base), "\n") {
		baseSet[l]++
	}
	added := map[int]bool{}
	for idx, l := range strings.Split(string(head), "\n") {
		if baseSet[l] > 0 {
			baseSet[l]--
		} else {
			added[idx+1] = true
		}
	}
	return added
}

// gitBatchBlobs fetches multiple git blob objects in a single `git cat-file --batch` process.
func gitBatchBlobs(repoRoot string, specs []string) (map[string][]byte, error) {
	result := make(map[string][]byte, len(specs))
	if len(specs) == 0 {
		return result, nil
	}

	unique := make([]string, 0, len(specs))
	seen := make(map[string]bool, len(specs))
	for _, s := range specs {
		if s == "" || seen[s] || strings.ContainsAny(s, "\r\n") {
			continue
		}
		seen[s] = true
		unique = append(unique, s)
	}
	if len(unique) == 0 {
		return result, nil
	}

	cmd := exec.Command("git", "cat-file", "--batch")
	cmd.Dir = repoRoot
	var stdinBuf bytes.Buffer
	for _, s := range unique {
		stdinBuf.WriteString(s)
		stdinBuf.WriteByte('\n')
	}
	cmd.Stdin = &stdinBuf

	stdoutPipe, err := cmd.StdoutPipe()
	if err != nil {
		return result, err
	}
	var stderr bytes.Buffer
	cmd.Stderr = &stderr

	if err := cmd.Start(); err != nil {
		return result, err
	}

	r := bufio.NewReaderSize(stdoutPipe, 64*1024)
	for _, spec := range unique {
		header, err := r.ReadString('\n')
		if err != nil {
			break
		}
		header = strings.TrimRight(header, "\r\n")
		if strings.HasSuffix(header, " missing") || strings.HasSuffix(header, " ambiguous") {
			continue
		}
		parts := strings.Split(header, " ")
		if len(parts) < 3 {
			continue
		}
		objType := parts[1]
		size, err := strconv.ParseInt(parts[2], 10, 64)
		if err != nil || size < 0 {
			continue
		}
		// Skip huge non-source blobs (>8MB) to keep memory bounded.
		if size > 8*1024*1024 || objType != "blob" {
			_, _ = io.CopyN(io.Discard, r, size)
			_, _ = r.ReadByte()
			continue
		}
		buf := make([]byte, size)
		if _, err := io.ReadFull(r, buf); err != nil {
			break
		}
		_, _ = r.ReadByte() // consume trailing LF after object payload
		result[spec] = buf
	}

	if err := cmd.Wait(); err != nil {
		return result, fmt.Errorf("git cat-file --batch: %w: %s", err, strings.TrimSpace(stderr.String()))
	}
	return result, nil
}

func detectDefaultBaseRef(repoRoot string) string {
	headSHA, err := gitStdout(repoRoot, "rev-parse", "HEAD")
	if err != nil {
		return ""
	}
	headSHA = strings.TrimSpace(headSHA)

	for _, candidate := range []string{"origin/main", "main", "origin/master", "master", "HEAD~1"} {
		if !gitVerifyRef(repoRoot, candidate) {
			continue
		}
		candSHA, err := gitStdout(repoRoot, "rev-parse", candidate)
		if err != nil {
			continue
		}
		if strings.TrimSpace(candSHA) != headSHA {
			return candidate
		}
	}
	return ""
}

func gitVerifyRef(repoRoot, ref string) bool {
	cmd := exec.Command("git", "rev-parse", "--verify", "--quiet", ref+"^{commit}")
	cmd.Dir = repoRoot
	return cmd.Run() == nil
}

func gitShowBlob(repoRoot, ref, path string) ([]byte, error) {
	return gitBytes(repoRoot, "show", ref+":"+path)
}

func gitStdout(dir string, args ...string) (string, error) {
	b, err := gitBytes(dir, args...)
	if err != nil {
		return "", err
	}
	return string(b), nil
}

func gitBytes(dir string, args ...string) ([]byte, error) {
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(stderr.String())
		if msg == "" {
			return nil, err
		}
		return nil, fmt.Errorf("%w: %s", err, msg)
	}
	return stdout.Bytes(), nil
}
