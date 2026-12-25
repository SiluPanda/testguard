package main

import (
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"github.com/SiluPanda/testguard/internal/config"
)

func runInit(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("init", flag.ContinueOnError)
	fs.SetOutput(stderr)

	var (
		force bool
		dir   string
	)
	fs.BoolVar(&force, "force", false, "Overwrite existing .testguard.yml")
	fs.StringVar(&dir, "dir", ".", "Directory where .testguard.yml should be created")

	fs.Usage = func() {
		_, _ = fmt.Fprint(stderr, `Usage:
  testguard init [flags]

Creates a starter .testguard.yml and prints ready-to-paste snippets for
Claude Code, Codex CLI, Cursor, OpenCode, git pre-commit, and GitHub Actions.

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

	cfgPath := filepath.Join(dir, ".testguard.yml")
	if _, err := os.Stat(cfgPath); err == nil && !force {
		_, _ = fmt.Fprintf(stdout, "Found existing %s (use --force to overwrite).\n\n", cfgPath)
	} else {
		if err := os.WriteFile(cfgPath, []byte(config.StarterYAML()), 0o644); err != nil {
			_, _ = fmt.Fprintf(stderr, "testguard init: write %s: %v\n", cfgPath, err)
			return exitError
		}
		_, _ = fmt.Fprintf(stdout, "Created %s\n\n", cfgPath)
	}

	_, _ = fmt.Fprint(stdout, initSnippets)
	return exitOK
}

const initSnippets = `--- 1. Claude Code (.claude/settings.json) ---------------------------------
{
  "hooks": {
    "PreToolUse": [
      {
        "matcher": "Edit|Write",
        "hooks": [{ "type": "command", "command": "testguard hook --agent claude" }]
      }
    ],
    "Stop": [
      {
        "hooks": [{ "type": "command", "command": "testguard hook --agent claude" }]
      }
    ]
  }
}

--- 2. Codex CLI (.codex/hooks.json) ---------------------------------------
{
  "hooks": {
    "PreToolUse": [
      {
        "matcher": "Edit|Write|Bash",
        "hooks": [{ "type": "command", "command": "testguard hook --agent codex" }]
      }
    ],
    "Stop": [
      {
        "hooks": [{ "type": "command", "command": "testguard hook --agent codex" }]
      }
    ]
  }
}

--- 3. Cursor (.cursor/hooks.json) -----------------------------------------
{
  "version": 1,
  "hooks": {
    "afterFileEdit": [
      { "command": "testguard check --worktree" }
    ],
    "stop": [
      { "command": "testguard hook --agent claude" }
    ]
  }
}

--- 4. OpenCode (opencode.json / pre-commit guard) -------------------------
{
  "$schema": "https://opencode.ai/config.json",
  "instructions": ["SKILL.md"],
  "hooks": {
    "postEdit": "testguard check --worktree"
  }
}

--- 5. git pre-commit (.pre-commit-config.yaml) ----------------------------
repos:
  - repo: local
    hooks:
      - id: testguard
        name: testguard (AST test-integrity gate)
        entry: testguard hook --agent pre-commit
        language: system
        pass_filenames: false

--- 6. GitHub Actions (.github/workflows/testguard.yml) --------------------
name: testguard
on: [pull_request]
permissions:
  contents: read
  security-events: write
jobs:
  testguard:
    runs-on: ubuntu-latest
    steps:
      - uses: actions/checkout@v4
        with:
          fetch-depth: 0
      - uses: SiluPanda/testguard@v0.2.0
        with:
          sarif-file: testguard.sarif
      - name: Upload SARIF
        if: always()
        uses: github/codeql-action/upload-sarif@v3
        with:
          sarif_file: testguard.sarif
`
