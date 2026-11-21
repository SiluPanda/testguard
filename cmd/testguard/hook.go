package main

import (
	"bytes"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/SiluPanda/testguard/internal/analyzer"
	"github.com/SiluPanda/testguard/internal/config"
	"github.com/SiluPanda/testguard/internal/gitdiff"
	"github.com/SiluPanda/testguard/internal/report"
	"github.com/SiluPanda/testguard/internal/rules"
)

// hookPayload represents JSON passed on stdin by Claude Code or Codex CLI hooks.
type hookPayload struct {
	HookEventName string         `json:"hook_event_name"`
	Event         string         `json:"event"`
	ToolName      string         `json:"tool_name"`
	ToolInput     map[string]any `json:"tool_input"`
	Cwd           string         `json:"cwd"`
	SessionID     string         `json:"session_id"`
}

type hookBlockResponse struct {
	Decision           string              `json:"decision"`
	Reason             string              `json:"reason"`
	HookSpecificOutput *hookSpecificOutput `json:"hookSpecificOutput,omitempty"`
}

type hookSpecificOutput struct {
	HookEventName            string `json:"hookEventName"`
	PermissionDecision       string `json:"permissionDecision"`
	PermissionDecisionReason string `json:"permissionDecisionReason"`
}

func runHook(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("hook", flag.ContinueOnError)
	fs.SetOutput(stderr)

	var (
		agent      string
		baseRef    string
		configPath string
		strict     bool
		repoDir    string
	)

	fs.StringVar(&agent, "agent", "auto", "Hook mode: auto | claude | codex | pre-commit")
	fs.StringVar(&baseRef, "base", "", "Optional base git ref to compare against")
	fs.StringVar(&configPath, "config", "", "Path to .testguard.yml config file")
	fs.BoolVar(&strict, "strict", false, "Promote warnings to errors")
	fs.StringVar(&repoDir, "repo", "", "Path to git repository (defaults to cwd or hook payload cwd)")

	fs.Usage = func() {
		_, _ = fmt.Fprint(stderr, `Usage:
  testguard hook [flags]

Modes:
  --agent pre-commit   Inspects staged changes; exits 1 on violation to abort git commit.
  --agent claude       Reads Claude Code hook JSON on stdin (PreToolUse, PostToolUse, Stop);
                       prints crisp findings to stderr, emits JSON block payload, exits 2 to block.
  --agent codex        Reads Codex CLI hook JSON on stdin; blocks with crisp stderr and exit 2.
  --agent auto         Detects JSON hook payload on stdin; falls back to pre-commit/worktree mode.

Flags:
`)
		fs.PrintDefaults()
	}

	if err := fs.Parse(args); err != nil {
		if err == flag.ErrHelp {
			return exitOK
		}
		return exitError
	}

	agent = strings.ToLower(strings.TrimSpace(agent))
	switch agent {
	case "auto", "claude", "codex", "pre-commit":
	default:
		_, _ = fmt.Fprintf(stderr, "testguard hook: unsupported --agent %q (expected auto, claude, codex, or pre-commit)\n", agent)
		return exitError
	}

	var payload hookPayload
	hasPayload := false

	if agent != "pre-commit" {
		if raw, ok := readNonInteractiveStdin(stdin); ok && len(bytes.TrimSpace(raw)) > 0 {
			if err := json.Unmarshal(raw, &payload); err == nil {
				hasPayload = true
			}
		}
	}

	effectiveAgent := agent
	if effectiveAgent == "auto" {
		if hasPayload {
			effectiveAgent = "claude"
		} else {
			effectiveAgent = "pre-commit"
		}
	}

	if repoDir == "" && payload.Cwd != "" {
		repoDir = payload.Cwd
	}

	// Handle pre-commit mode directly against staged changes.
	if effectiveAgent == "pre-commit" {
		diffRes, err := gitdiff.Collect(gitdiff.Options{
			RepoDir: repoDir,
			Mode:    gitdiff.ModeStaged,
			BaseRef: baseRef,
		})
		if err != nil {
			_, _ = fmt.Fprintf(stderr, "testguard hook: %v\n", err)
			return exitError
		}
		cfg, err := config.Load(diffRes.RepoRoot, configPath)
		if err != nil {
			_, _ = fmt.Fprintf(stderr, "testguard hook: %v\n", err)
			return exitError
		}
		res, err := rules.Evaluate(diffRes, rules.EvaluateOptions{Config: cfg, Strict: strict})
		if err != nil {
			_, _ = fmt.Fprintf(stderr, "testguard hook: %v\n", err)
			return exitError
		}
		if !res.Passed {
			_, _ = fmt.Fprint(stderr, report.FormatHookStderr(res))
			return exitFindings
		}
		return exitOK
	}

	// Claude Code / Codex CLI agent hook mode.
	eventName := payload.HookEventName
	if eventName == "" {
		eventName = payload.Event
	}

	// Fast path for PreToolUse Edit/Write: evaluate the proposed edit in memory before it hits disk.
	if strings.EqualFold(eventName, "PreToolUse") && isFileMutationTool(payload.ToolName) {
		if checkRes, ok, err := evaluatePreToolEdit(repoDir, baseRef, configPath, strict, payload); err == nil && ok {
			if !checkRes.Passed {
				return emitAgentBlock(eventName, checkRes, stdout, stderr)
			}
			return exitOK
		}
	}

	// Determine diff mode for PostToolUse, Stop, or PreToolUse Bash (e.g. `git commit`).
	diffMode := gitdiff.ModeWorktree
	if strings.EqualFold(payload.ToolName, "Bash") || strings.EqualFold(payload.ToolName, "shell") {
		if cmdStr, ok := payload.ToolInput["command"].(string); ok {
			if strings.Contains(cmdStr, "git commit") && !strings.Contains(cmdStr, " -a") && !strings.Contains(cmdStr, "--all") {
				diffMode = gitdiff.ModeStaged
			}
		}
	}

	diffRes, err := gitdiff.Collect(gitdiff.Options{
		RepoDir: repoDir,
		Mode:    diffMode,
		BaseRef: baseRef,
	})
	if err != nil {
		// If invoked outside a git repository during an agent session, fail open rather than breaking unrelated sessions.
		if strings.Contains(err.Error(), "not a git repository") {
			return exitOK
		}
		_, _ = fmt.Fprintf(stderr, "testguard hook: %v\n", err)
		return exitError
	}

	cfg, err := config.Load(diffRes.RepoRoot, configPath)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "testguard hook: %v\n", err)
		return exitError
	}

	res, err := rules.Evaluate(diffRes, rules.EvaluateOptions{Config: cfg, Strict: strict})
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "testguard hook: %v\n", err)
		return exitError
	}

	if !res.Passed {
		return emitAgentBlock(eventName, res, stdout, stderr)
	}
	return exitOK
}

func emitAgentBlock(eventName string, res *rules.CheckResult, stdout, stderr io.Writer) int {
	reason := report.FormatHookStderr(res)
	_, _ = fmt.Fprint(stderr, reason)

	resp := hookBlockResponse{
		Decision: "block",
		Reason:   strings.TrimSpace(reason),
	}
	if strings.EqualFold(eventName, "PreToolUse") {
		resp.HookSpecificOutput = &hookSpecificOutput{
			HookEventName:            "PreToolUse",
			PermissionDecision:       "deny",
			PermissionDecisionReason: strings.TrimSpace(reason),
		}
	}
	_ = json.NewEncoder(stdout).Encode(resp)

	// Claude Code & Codex hooks treat exit code 2 as a hard blocking rejection that feeds stderr back to the model.
	return exitError
}

func readNonInteractiveStdin(r io.Reader) ([]byte, bool) {
	if r == nil {
		return nil, false
	}
	if f, ok := r.(*os.File); ok {
		info, err := f.Stat()
		if err != nil {
			return nil, false
		}
		if (info.Mode() & os.ModeCharDevice) != 0 {
			return nil, false
		}
	}
	data, err := io.ReadAll(io.LimitReader(r, 2*1024*1024))
	if err != nil {
		return nil, false
	}
	return data, true
}

func isFileMutationTool(tool string) bool {
	switch strings.ToLower(strings.TrimSpace(tool)) {
	case "edit", "write", "multiedit", "replace_file_content", "write_to_file":
		return true
	}
	return false
}

func evaluatePreToolEdit(repoDir, baseRef, configPath string, strict bool, payload hookPayload) (*rules.CheckResult, bool, error) {
	filePath, _ := payload.ToolInput["file_path"].(string)
	if filePath == "" {
		return nil, false, nil
	}
	if analyzer.DetectLanguage(filePath) == analyzer.LangUnknown {
		return nil, false, nil
	}

	dir := repoDir
	if dir == "" {
		dir = filepath.Dir(filePath)
	}
	topCmd := exec.Command("git", "rev-parse", "--show-toplevel")
	topCmd.Dir = dir
	topOut, err := topCmd.Output()
	if err != nil {
		return nil, false, err
	}
	repoRoot := strings.TrimSpace(string(topOut))
	if resolvedRoot, err := filepath.EvalSymlinks(repoRoot); err == nil {
		repoRoot = resolvedRoot
	}

	absPath := filePath
	if !filepath.IsAbs(absPath) {
		absPath = filepath.Join(repoRoot, absPath)
	}
	if resolvedFile, err := filepath.EvalSymlinks(absPath); err == nil {
		absPath = resolvedFile
	} else if resolvedDir, err := filepath.EvalSymlinks(filepath.Dir(absPath)); err == nil {
		absPath = filepath.Join(resolvedDir, filepath.Base(absPath))
	}
	relPath, err := filepath.Rel(repoRoot, absPath)
	if err != nil || strings.HasPrefix(relPath, "..") {
		return nil, false, nil
	}
	relPath = filepath.ToSlash(relPath)

	// Read base content from git HEAD (or baseRef), falling back to current file on disk.
	ref := baseRef
	if ref == "" {
		ref = "HEAD"
	}
	var baseContent []byte
	showCmd := exec.Command("git", "show", ref+":"+relPath)
	showCmd.Dir = repoRoot
	if out, err := showCmd.Output(); err == nil {
		baseContent = out
	}

	currentDisk, _ := os.ReadFile(absPath)
	if len(baseContent) == 0 && len(currentDisk) > 0 {
		baseContent = currentDisk
	}

	var proposed []byte
	if content, ok := payload.ToolInput["content"].(string); ok {
		proposed = []byte(content)
	} else if oldStr, okOld := payload.ToolInput["old_string"].(string); okOld {
		newStr, _ := payload.ToolInput["new_string"].(string)
		src := string(currentDisk)
		if src == "" {
			src = string(baseContent)
		}
		if oldStr == "" || !strings.Contains(src, oldStr) {
			return nil, false, nil
		}
		proposed = []byte(strings.Replace(src, oldStr, newStr, 1))
	} else {
		return nil, false, nil
	}

	addedLines := computeAddedLinesSimple(baseContent, proposed)
	status := gitdiff.StatusModified
	if len(baseContent) == 0 {
		status = gitdiff.StatusAdded
	}

	diffRes := &gitdiff.DiffResult{
		RepoRoot:    repoRoot,
		BaseRef:     ref,
		TargetLabel: "proposed-edit",
		Files: []gitdiff.FileDiff{
			{
				Status:      status,
				OldPath:     relPath,
				NewPath:     relPath,
				BaseContent: baseContent,
				HeadContent: proposed,
				AddedLines:  addedLines,
			},
		},
	}

	cfg, err := config.Load(repoRoot, configPath)
	if err != nil {
		return nil, false, err
	}
	res, err := rules.Evaluate(diffRes, rules.EvaluateOptions{Config: cfg, Strict: strict})
	if err != nil {
		return nil, false, err
	}
	return res, true, nil
}

func computeAddedLinesSimple(base, head []byte) map[int]bool {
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
