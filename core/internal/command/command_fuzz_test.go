package command

import (
	"strings"
	"testing"
)

// FuzzParseExplicitShell tests shell parsing logic
func FuzzParseExplicitShell(f *testing.F) {
	// Seed with shell command patterns
	f.Add("sh -c echo hello")
	f.Add("/bin/sh -c 'ls -la'")
	f.Add("bash -c 'echo $HOME'")
	f.Add("/usr/bin/env sh -c test")
	f.Add("not-shell command")
	f.Add("sh-not-shell")
	f.Add("sh -c")
	f.Add("sh -c ''")

	f.Fuzz(func(t *testing.T, cmdStr string) {
		if len(cmdStr) > 500 {
			t.Skip("command too long")
		}

		// Test parseExplicitShell - should not panic
		func() {
			defer func() {
				if r := recover(); r != nil {
					t.Errorf("parseExplicitShell panicked: %v", r)
				}
			}()

			shellPath, afterCArg, matched := parseExplicitShell(cmdStr)

			// Basic validation of results
			if matched {
				if shellPath == "" {
					t.Error("matched but shellPath is empty")
				}
				// afterCArg can be empty (e.g., "sh -c ''")

				// Verify the parsing makes sense
				if !strings.Contains(cmdStr, "-c") {
					t.Errorf("matched shell pattern but no -c in command: %s", cmdStr)
				}
			} else {
				// If not matched, outputs should be empty
				if shellPath != "" || afterCArg != "" {
					t.Errorf("not matched but outputs not empty: shell=%s, after=%s", shellPath, afterCArg)
				}
			}

			// Test that the parsing is consistent
			if matched {
				// Re-parse should give same result
				shellPath2, afterCArg2, matched2 := parseExplicitShell(cmdStr)
				if shellPath != shellPath2 || afterCArg != afterCArg2 || matched != matched2 {
					t.Errorf("inconsistent parsing results")
				}
			}
		}()
	})
}
