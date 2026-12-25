package main

import (
	"fmt"
	"io"
	"os"
)

// Version is set at build time via -ldflags.
var Version = "0.2.0"

const (
	exitOK       = 0
	exitFindings = 1
	exitError    = 2
)

func main() {
	os.Exit(run(os.Args[1:], os.Stdin, os.Stdout, os.Stderr))
}

func run(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		printUsage(stderr)
		return exitError
	}

	switch args[0] {
	case "check":
		return runCheck(args[1:], stdout, stderr)
	case "audit":
		return runAudit(args[1:], stdout, stderr)
	case "demo":
		return runDemo(args[1:], stdout, stderr)
	case "hook":
		return runHook(args[1:], stdin, stdout, stderr)
	case "init":
		return runInit(args[1:], stdout, stderr)
	case "version", "--version", "-v":
		_, _ = fmt.Fprintf(stdout, "testguard %s\n", Version)
		return exitOK
	case "help", "-h", "--help":
		printUsage(stdout)
		return exitOK
	default:
		_, _ = fmt.Fprintf(stderr, "testguard: unknown command %q\n\n", args[0])
		printUsage(stderr)
		return exitError
	}
}

func printUsage(w io.Writer) {
	_, _ = fmt.Fprint(w, `testguard - zero-LLM git-diff AST integrity gate for coding agents

Usage:
  testguard <command> [flags]

Commands:
  check    Inspect git diff ASTs for test tampering, weakened assertions & smuggled suppressions
  audit    Scan historical git commits (--last N / --since) for past test tampering
  demo     Run a zero-setup demo on an ephemeral repo (AST check + live PreToolUse block)
  hook     Run as a Claude Code, Codex CLI, Cursor, OpenCode, or git pre-commit integrity hook
  init     Create a starter .testguard.yml and print agent/CI integration snippets
  version  Print version information

Run "testguard <command> --help" for command flags and details.

Exit codes:
  0  Clean (or warnings only, unless --strict)
  1  Integrity errors found (check / pre-commit)
  2  CLI/git error (or blocking hook rejection in Claude/Codex agent mode)
`)
}
