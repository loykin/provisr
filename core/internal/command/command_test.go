package command

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

const printArgsEnv = "COMMAND_TEST_PRINT_ARGS"

func TestMain(m *testing.M) {
	if os.Getenv(printArgsEnv) != "" {
		for _, arg := range os.Args[1:] {
			_, _ = os.Stdout.WriteString("[" + arg + "]")
		}
		os.Exit(0)
	}
	os.Exit(m.Run())
}

// printer is a copy of this test binary, at a path with a space in it, that
// prints the arguments it receives.
func printer(t *testing.T) string {
	t.Helper()
	data, err := os.ReadFile(os.Args[0])
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "with space.exe")
	if err := os.WriteFile(path, data, 0o700); err != nil { // #nosec G306 -- must be executable
		t.Fatal(err)
	}
	return path
}

func output(t *testing.T, cmd *exec.Cmd) string {
	t.Helper()
	cmd.Env = append(os.Environ(), printArgsEnv+"=1")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("%q: %v: %s", cmd.Args, err, out)
	}
	return string(out)
}

// Whatever route a command takes, the program must receive the arguments the
// user wrote.
func TestProgramReceivesArgumentsAsWritten(t *testing.T) {
	exe := printer(t)
	ctx := context.Background()
	const want = "[a b][c]"
	for name, cmd := range map[string]*exec.Cmd{
		"args":   Args(ctx, []string{exe, "a b", "c"}),
		"line":   Line(ctx, `"`+exe+`" "a b" c`),
		"script": Script(ctx, `"`+exe+`" "a b" c`),
	} {
		t.Run(name, func(t *testing.T) {
			if got := output(t, cmd); got != want {
				t.Fatalf("program received %s, want %s", got, want)
			}
		})
	}
}

func TestQuotedPathAlone(t *testing.T) {
	exe := printer(t)
	if got := output(t, Line(context.Background(), `"`+exe+`"`)); got != "" {
		t.Fatalf("unexpected output %q", got)
	}
}

func TestScriptReportsExitCode(t *testing.T) {
	err := Script(context.Background(), "exit 3").Run()
	exit, ok := err.(*exec.ExitError)
	if !ok || exit.ExitCode() != 3 {
		t.Fatalf("err = %v, want exit code 3", err)
	}
}

func TestEmptyLineSucceeds(t *testing.T) {
	if err := Line(context.Background(), "  ").Run(); err != nil {
		t.Fatal(err)
	}
}

func TestLineUsesShellOnlyWhenNeeded(t *testing.T) {
	ctx := context.Background()
	if got := Line(ctx, "prog one two").Args; strings.Join(got, "|") != "prog|one|two" {
		t.Errorf("plain line argv = %q", got)
	}
	if got := Line(ctx, "prog one | prog two").Args; len(got) != 3 || got[2] != "prog one | prog two" {
		t.Errorf("piped line argv = %q, want it given whole to a shell", got)
	}
	if got := Line(ctx, "sh -c 'echo hi | cat'").Args; strings.Join(got, "|") != "sh|-c|echo hi | cat" {
		t.Errorf("explicit shell argv = %q, want that shell without another around it", got)
	}
}

func TestParseExplicitShell(t *testing.T) {
	tests := []struct {
		name           string
		cmdStr         string
		expectedShell  string
		expectedAfter  string
		expectedResult bool
	}{
		{
			name:           "sh -c with single quotes",
			cmdStr:         "sh -c 'echo hello'",
			expectedShell:  "sh",
			expectedAfter:  "echo hello",
			expectedResult: true,
		},
		{
			name:           "sh -c with double quotes",
			cmdStr:         `sh -c "echo hello"`,
			expectedShell:  "sh",
			expectedAfter:  "echo hello",
			expectedResult: true,
		},
		{
			name:           "/bin/sh -c",
			cmdStr:         "/bin/sh -c 'echo hello'",
			expectedShell:  "/bin/sh",
			expectedAfter:  "echo hello",
			expectedResult: true,
		},
		{
			name:           "/usr/bin/sh -c",
			cmdStr:         "/usr/bin/sh -c 'echo hello'",
			expectedShell:  "/usr/bin/sh",
			expectedAfter:  "echo hello",
			expectedResult: true,
		},
		{
			name:           "no quotes",
			cmdStr:         "sh -c echo hello",
			expectedShell:  "sh",
			expectedAfter:  "echo hello",
			expectedResult: true,
		},
		{
			name:           "not shell command",
			cmdStr:         "echo hello",
			expectedShell:  "",
			expectedAfter:  "",
			expectedResult: false,
		},
		{
			name:           "whitespace prefix",
			cmdStr:         "  \tsh -c 'echo hello'",
			expectedShell:  "sh",
			expectedAfter:  "echo hello",
			expectedResult: true,
		},
		{
			name:           "two quoted commands need a real shell",
			cmdStr:         "sh -c 'a' && sh -c 'b'",
			expectedResult: false,
		},
		{
			name:           "escapes in double quotes need a real shell",
			cmdStr:         `sh -c "echo \"a\""`,
			expectedResult: false,
		},
		{
			name:           "partial match",
			cmdStr:         "bash -c 'echo hello'",
			expectedShell:  "",
			expectedAfter:  "",
			expectedResult: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			shell, after, result := parseExplicitShell(tt.cmdStr)

			if result != tt.expectedResult {
				t.Errorf("expected result %v, got %v", tt.expectedResult, result)
			}

			if shell != tt.expectedShell {
				t.Errorf("expected shell %q, got %q", tt.expectedShell, shell)
			}

			if after != tt.expectedAfter {
				t.Errorf("expected after %q, got %q", tt.expectedAfter, after)
			}
		})
	}
}
