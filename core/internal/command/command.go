// Package command is the only place that decides how a configured command is
// executed: whether a shell is involved, which one, and how text reaches it
// unchanged. Callers set the working directory and environment.
package command

import (
	"context"
	"os/exec"
	"strings"
)

// shellSyntax lists the characters that need a shell to be interpreted.
const shellSyntax = "|&;<>*?`$\"'(){}[]~"

// Args executes argv directly. No shell is involved.
func Args(ctx context.Context, argv []string) *exec.Cmd {
	// #nosec G204 -- running configured commands is the purpose of provisr
	return exec.CommandContext(ctx, argv[0], argv[1:]...)
}

// Line executes a command line, using a shell only when its text needs one.
// A line that is itself "sh -c <script>" runs that sh directly instead of
// being wrapped in another shell.
func Line(ctx context.Context, line string) *exec.Cmd {
	line = strings.TrimSpace(line)
	if shell, script, ok := parseExplicitShell(line); ok {
		return Args(ctx, []string{shell, "-c", script})
	}
	if line == "" || strings.ContainsAny(line, shellSyntax) {
		return Script(ctx, line)
	}
	return Args(ctx, strings.Fields(line))
}

// Script always executes text with the shell of the operating system: /bin/sh
// on Unix and cmd on Windows. The shell receives the text verbatim.
func Script(ctx context.Context, script string) *exec.Cmd {
	return shellCommand(ctx, script)
}

// parseExplicitShell splits "sh -c <script>" into the shell and its script.
// Lines whose quoting only a shell can resolve are not matched.
func parseExplicitShell(line string) (shell, script string, ok bool) {
	line = strings.TrimLeft(line, " \t")
	for _, shell := range []string{"sh", "/bin/sh", "/usr/bin/sh"} {
		script, found := strings.CutPrefix(line, shell+" -c ")
		if !found {
			continue
		}
		if script == "" || (script[0] != '\'' && script[0] != '"') {
			return shell, script, true
		}
		quote := script[:1]
		inner, closed := strings.CutSuffix(script[1:], quote)
		if !closed || strings.Contains(inner, quote) || (quote == `"` && strings.Contains(inner, `\`)) {
			return "", "", false
		}
		return shell, inner, true
	}
	return "", "", false
}
