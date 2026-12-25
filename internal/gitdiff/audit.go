package gitdiff

import (
	"bytes"
	"fmt"
	"os"
	"regexp"
	"strconv"
	"strings"
)

const zeroBlobSHA = "0000000000000000000000000000000000000000"

// AuditOptions configures historical commit scanning for `testguard audit`.
type AuditOptions struct {
	RepoDir     string
	Last        int    // Max commits to scan; if 0 and Since == "", defaults to 100.
	Since       string // Optional git --since date filter (also accepts shorthands like "30d", "2w").
	Branch      string // Optional rev/branch to walk (defaults to HEAD).
	IncludePath func(path string) bool
}

// AuditCommit represents one historical commit with its reconstructed DiffResult.
type AuditCommit struct {
	SHA      string
	ShortSHA string
	Date     string
	Author   string
	Subject  string
	Diff     *DiffResult
}

// AuditCollection holds all parsed historical commits and repository metadata.
type AuditCollection struct {
	RepoRoot       string
	Branch         string
	CommitsScanned int
	Commits        []AuditCommit // Only commits with at least one included file change.
}

var reShortDuration = regexp.MustCompile(`^(\d+)\s*([dwmy])$`)

// NormalizeSince turns friendly shorthands like "30d" or "2w" into git --since expressions.
func NormalizeSince(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	m := reShortDuration.FindStringSubmatch(strings.ToLower(s))
	if len(m) != 3 {
		return s
	}
	n := m[1]
	switch m[2] {
	case "d":
		return n + " days ago"
	case "w":
		return n + " weeks ago"
	case "m":
		return n + " months ago"
	case "y":
		return n + " years ago"
	default:
		return s
	}
}

type rawAuditEntry struct {
	status  ChangeStatus
	oldSHA  string
	newSHA  string
	oldPath string
	newPath string
}

type rawAuditCommit struct {
	sha      string
	shortSHA string
	date     string
	author   string
	subject  string
	body     string
	entries  []rawAuditEntry
}

// CollectAudit walks commit history in a single git-log call and batches all needed blob reads
// through a single `git cat-file --batch` invocation.
func CollectAudit(opts AuditOptions) (*AuditCollection, error) {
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

	branch := strings.TrimSpace(opts.Branch)
	if branch == "" {
		branch = "HEAD"
	}
	if !gitVerifyRef(repoRoot, branch) {
		return nil, fmt.Errorf("git ref %q does not exist", branch)
	}

	since := NormalizeSince(opts.Since)
	last := opts.Last
	if last <= 0 && since == "" {
		last = 100
	}

	args := []string{
		"log",
		"--no-merges",
		"--raw",
		"--no-abbrev",
		"-M",
		"-z",
		"--date=short",
		"--format=%x1eTG_COMMIT%x00%H%x00%h%x00%ad%x00%an%x00%s%x00%B%x1d",
	}
	if last > 0 {
		args = append(args, "-n", strconv.Itoa(last))
	}
	if since != "" {
		args = append(args, "--since="+since)
	}
	args = append(args, branch)

	rawLog, err := gitBytes(repoRoot, args...)
	if err != nil {
		return nil, fmt.Errorf("git log: %w", err)
	}

	parsedCommits := parseRawAuditLog(rawLog)
	if len(parsedCommits) == 0 {
		return &AuditCollection{
			RepoRoot:       repoRoot,
			Branch:         branch,
			CommitsScanned: 0,
		}, nil
	}

	// Filter to relevant files and collect all unique blob SHAs needed across the entire history window.
	var blobSpecs []string
	var keptCommits []rawAuditCommit

	for _, c := range parsedCommits {
		var filtered []rawAuditEntry
		for _, e := range c.entries {
			include := true
			if opts.IncludePath != nil {
				include = (e.newPath != "" && opts.IncludePath(e.newPath)) ||
					(e.oldPath != "" && opts.IncludePath(e.oldPath))
			}
			if !include {
				continue
			}
			filtered = append(filtered, e)
			if e.status != StatusAdded && isValidBlobSHA(e.oldSHA) {
				blobSpecs = append(blobSpecs, e.oldSHA)
			}
			if e.status != StatusDeleted && isValidBlobSHA(e.newSHA) {
				blobSpecs = append(blobSpecs, e.newSHA)
			}
		}
		if len(filtered) > 0 {
			c.entries = filtered
			keptCommits = append(keptCommits, c)
		}
	}

	blobs, err := gitBatchBlobs(repoRoot, blobSpecs)
	if err != nil {
		return nil, err
	}

	out := &AuditCollection{
		RepoRoot:       repoRoot,
		Branch:         branch,
		CommitsScanned: len(parsedCommits),
		Commits:        make([]AuditCommit, 0, len(keptCommits)),
	}

	for _, c := range keptCommits {
		files := make([]FileDiff, 0, len(c.entries))
		for _, e := range c.entries {
			var baseContent, headContent []byte
			if e.status != StatusAdded && isValidBlobSHA(e.oldSHA) {
				baseContent = blobs[e.oldSHA]
			}
			if e.status != StatusDeleted && isValidBlobSHA(e.newSHA) {
				headContent = blobs[e.newSHA]
			}
			var addedLines map[int]bool
			if len(headContent) > 0 {
				if e.status == StatusAdded {
					lineCount := bytes.Count(headContent, []byte{'\n'}) + 1
					addedLines = make(map[int]bool, lineCount)
					for i := 1; i <= lineCount; i++ {
						addedLines[i] = true
					}
				} else {
					addedLines = ComputeAddedLines(baseContent, headContent)
				}
			}
			files = append(files, FileDiff{
				Status:      e.status,
				OldPath:     e.oldPath,
				NewPath:     e.newPath,
				BaseContent: baseContent,
				HeadContent: headContent,
				AddedLines:  addedLines,
			})
		}

		allows := parseCommitAllowsFromBody(c.sha, c.body)
		out.Commits = append(out.Commits, AuditCommit{
			SHA:      c.sha,
			ShortSHA: c.shortSHA,
			Date:     c.date,
			Author:   c.author,
			Subject:  c.subject,
			Diff: &DiffResult{
				RepoRoot:     repoRoot,
				BaseRef:      c.shortSHA + "~1",
				TargetLabel:  c.shortSHA,
				Files:        files,
				CommitAllows: allows,
			},
		})
	}

	return out, nil
}

func isValidBlobSHA(sha string) bool {
	return sha != "" && sha != zeroBlobSHA && !strings.HasPrefix(sha, "0000000")
}

func parseRawAuditLog(raw []byte) []rawAuditCommit {
	marker := []byte("\x1eTG_COMMIT\x00")
	chunks := bytes.Split(raw, marker)
	commits := make([]rawAuditCommit, 0, len(chunks))

	for _, chunk := range chunks {
		if len(chunk) == 0 {
			continue
		}
		sepIdx := bytes.IndexByte(chunk, '\x1d')
		if sepIdx < 0 {
			continue
		}
		metaBytes := chunk[:sepIdx]
		diffBytes := chunk[sepIdx+1:]

		metaParts := bytes.SplitN(metaBytes, []byte{0}, 6)
		if len(metaParts) < 6 {
			continue
		}

		fullSHA := strings.TrimSpace(string(metaParts[0]))
		shortSHA := strings.TrimSpace(string(metaParts[1]))
		if len(shortSHA) > 7 {
			shortSHA = shortSHA[:7]
		} else if shortSHA == "" && len(fullSHA) >= 7 {
			shortSHA = fullSHA[:7]
		}
		c := rawAuditCommit{
			sha:      fullSHA,
			shortSHA: shortSHA,
			date:     strings.TrimSpace(string(metaParts[2])),
			author:   strings.TrimSpace(string(metaParts[3])),
			subject:  strings.TrimSpace(string(metaParts[4])),
			body:     string(metaParts[5]),
		}

		// Parse raw diff entries: :oldmode newmode oldsha newsha status\0path[\0newpath]\0
		diffBytes = bytes.TrimLeft(diffBytes, "\x00\n\r ")
		if len(diffBytes) > 0 {
			c.entries = parseRawDiffZ(diffBytes)
		}
		commits = append(commits, c)
	}
	return commits
}

func parseRawDiffZ(raw []byte) []rawAuditEntry {
	tokens := bytes.Split(raw, []byte{0})
	var entries []rawAuditEntry

	for i := 0; i < len(tokens); {
		tok := strings.TrimLeft(string(tokens[i]), "\n\r ")
		if !strings.HasPrefix(tok, ":") {
			i++
			continue
		}
		fields := strings.Fields(tok[1:])
		if len(fields) < 5 {
			i++
			continue
		}
		oldMode := fields[0]
		newMode := fields[1]
		oldSHA := fields[2]
		newSHA := fields[3]
		statusToken := fields[4]
		if statusToken == "" {
			i++
			continue
		}
		code := statusToken[0]

		// Skip gitlinks (submodules, mode 160000).
		isSubmodule := oldMode == "160000" || newMode == "160000"

		switch code {
		case 'R', 'C':
			if i+2 < len(tokens) {
				if !isSubmodule {
					st := StatusRenamed
					if code == 'C' {
						st = StatusCopied
					}
					entries = append(entries, rawAuditEntry{
						status:  st,
						oldSHA:  oldSHA,
						newSHA:  newSHA,
						oldPath: string(tokens[i+1]),
						newPath: string(tokens[i+2]),
					})
				}
				i += 3
				continue
			}
		case 'A':
			if i+1 < len(tokens) {
				if !isSubmodule {
					entries = append(entries, rawAuditEntry{
						status:  StatusAdded,
						oldSHA:  oldSHA,
						newSHA:  newSHA,
						newPath: string(tokens[i+1]),
					})
				}
				i += 2
				continue
			}
		case 'D':
			if i+1 < len(tokens) {
				if !isSubmodule {
					entries = append(entries, rawAuditEntry{
						status:  StatusDeleted,
						oldSHA:  oldSHA,
						newSHA:  newSHA,
						oldPath: string(tokens[i+1]),
					})
				}
				i += 2
				continue
			}
		case 'M', 'T':
			if i+1 < len(tokens) {
				if !isSubmodule {
					p := string(tokens[i+1])
					entries = append(entries, rawAuditEntry{
						status:  StatusModified,
						oldSHA:  oldSHA,
						newSHA:  newSHA,
						oldPath: p,
						newPath: p,
					})
				}
				i += 2
				continue
			}
		}
		i++
	}
	return entries
}

func parseCommitAllowsFromBody(sha, body string) []CommitAllow {
	var allows []CommitAllow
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
	return allows
}
