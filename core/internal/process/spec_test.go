package process

import (
	"strings"
	"testing"

	"github.com/loykin/provisr/core/internal/logger"
)

func TestSpec_Validate(t *testing.T) {
	tests := []struct {
		name        string
		spec        Spec
		expectErr   bool
		errContains string
	}{
		{
			name: "valid spec",
			spec: Spec{
				Name:    "test-process",
				Command: "echo hello",
			},
			expectErr: false,
		},
		{
			name: "empty name",
			spec: Spec{
				Name:    "",
				Command: "echo hello",
			},
			expectErr:   true,
			errContains: "process requires name",
		},
		{
			name: "whitespace only name",
			spec: Spec{
				Name:    "   ",
				Command: "echo hello",
			},
			expectErr:   true,
			errContains: "process requires name",
		},
		{
			name: "empty command",
			spec: Spec{
				Name:    "test-process",
				Command: "",
			},
			expectErr:   true,
			errContains: "requires command",
		},
		{
			name: "whitespace only command",
			spec: Spec{
				Name:    "test-process",
				Command: "   ",
			},
			expectErr:   true,
			errContains: "requires command",
		},
		{
			name: "detached with file logging should fail",
			spec: Spec{
				Name:     "test-process",
				Command:  "echo hello",
				Detached: true,
				Log: logger.Config{
					File: logger.FileConfig{
						Dir: "/tmp/logs",
					},
				},
			},
			expectErr:   true,
			errContains: "detached=true cannot be combined with log outputs",
		},
		{
			name: "detached with stdout path should fail",
			spec: Spec{
				Name:     "test-process",
				Command:  "echo hello",
				Detached: true,
				Log: logger.Config{
					File: logger.FileConfig{
						StdoutPath: "/tmp/stdout.log",
					},
				},
			},
			expectErr:   true,
			errContains: "detached=true cannot be combined with log outputs",
		},
		{
			name: "detached with stderr path should fail",
			spec: Spec{
				Name:     "test-process",
				Command:  "echo hello",
				Detached: true,
				Log: logger.Config{
					File: logger.FileConfig{
						StderrPath: "/tmp/stderr.log",
					},
				},
			},
			expectErr:   true,
			errContains: "detached=true cannot be combined with log outputs",
		},
		{
			name: "detached without file logging should pass",
			spec: Spec{
				Name:     "test-process",
				Command:  "echo hello",
				Detached: true,
			},
			expectErr: false,
		},
		// Args field validation
		{
			name:      "valid spec with args only",
			spec:      Spec{Name: "p", Args: []string{"sleep", "1"}},
			expectErr: false,
		},
		{
			name:        "args[0] empty string should fail",
			spec:        Spec{Name: "p", Args: []string{"", "--flag"}},
			expectErr:   true,
			errContains: "args[0] must not be empty",
		},
		{
			name:        "both command and args should fail",
			spec:        Spec{Name: "p", Command: "echo hi", Args: []string{"sleep", "1"}},
			expectErr:   true,
			errContains: "mutually exclusive",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := tt.spec.Validate()

			if tt.expectErr {
				if err == nil {
					t.Fatal("expected error but got none")
				}
				if tt.errContains != "" && !strings.Contains(err.Error(), tt.errContains) {
					t.Errorf("expected error to contain %q, got %v", tt.errContains, err)
				}
			} else {
				if err != nil {
					t.Fatalf("unexpected error: %v", err)
				}
			}
		})
	}
}

func TestSpec_DeepCopy(t *testing.T) {
	original := &Spec{
		Name:    "test-process",
		Command: "echo hello",
		Env:     []string{"VAR1=value1", "VAR2=value2"},
		DetectorConfigs: []DetectorConfig{
			{Type: "pidfile", Path: "/tmp/test.pid"},
			{Type: "command", Command: "pgrep test"},
		},
		Log: logger.Config{
			File: logger.FileConfig{
				Dir: "/tmp/logs",
			},
		},
	}

	deepCopy := original.DeepCopy()

	if deepCopy == nil {
		t.Fatal("DeepCopy returned nil")
	}

	if deepCopy == original {
		t.Error("DeepCopy returned the same instance")
	}

	if deepCopy.Name != original.Name {
		t.Errorf("Name not copied correctly: got %q, want %q", deepCopy.Name, original.Name)
	}

	if deepCopy.Command != original.Command {
		t.Errorf("Command not copied correctly: got %q, want %q", deepCopy.Command, original.Command)
	}

	if len(deepCopy.Env) != len(original.Env) {
		t.Errorf("Env length mismatch: got %d, want %d", len(deepCopy.Env), len(original.Env))
	}

	deepCopy.Env[0] = "MODIFIED=value"
	if original.Env[0] == "MODIFIED=value" {
		t.Error("Modifying copy.Env affected original")
	}

	if len(deepCopy.DetectorConfigs) != len(original.DetectorConfigs) {
		t.Errorf("DetectorConfigs length mismatch: got %d, want %d", len(deepCopy.DetectorConfigs), len(original.DetectorConfigs))
	}

	deepCopy.DetectorConfigs[0].Type = "modified"
	if original.DetectorConfigs[0].Type == "modified" {
		t.Error("Modifying copy.DetectorConfigs affected original")
	}
}

func TestSpec_DeepCopy_Args(t *testing.T) {
	original := &Spec{
		Name: "p",
		Args: []string{"sleep", "1"},
	}
	copy := original.DeepCopy()

	if len(copy.Args) != len(original.Args) {
		t.Fatalf("Args length mismatch: got %d, want %d", len(copy.Args), len(original.Args))
	}

	copy.Args[0] = "modified"
	if original.Args[0] == "modified" {
		t.Error("Modifying copy.Args affected original")
	}
}

func TestSpec_DeepCopy_Nil(t *testing.T) {
	var spec *Spec
	deepCopy := spec.DeepCopy()
	if deepCopy != nil {
		t.Errorf("DeepCopy of nil should return nil, got %v", deepCopy)
	}
}

func TestBuildCommand_EmptyCommand(t *testing.T) {
	spec := Spec{
		Name:    "test",
		Command: "",
	}
	cmd := spec.BuildCommand()

	// Cross-platform test - just ensure we get a valid command
	if cmd == nil || cmd.Path == "" {
		t.Errorf("expected valid command for empty string, got %v", cmd)
	}
}

func TestBuildCommand_SimpleCommand(t *testing.T) {
	spec := Spec{
		Name:    "test",
		Command: "ls -la",
	}
	cmd := spec.BuildCommand()

	if !(cmd.Path == "ls" || strings.HasSuffix(cmd.Path, "/ls") || strings.HasSuffix(cmd.Path, "\\ls.exe")) {
		t.Errorf("expected ls or a path ending with /ls or \\ls.exe, got %q", cmd.Path)
	}

	expected := []string{"ls", "-la"}
	if len(cmd.Args) != len(expected) {
		t.Errorf("expected args %v, got %v", expected, cmd.Args)
	}

	for i, arg := range expected {
		if i >= len(cmd.Args) || cmd.Args[i] != arg {
			t.Errorf("expected arg[%d] = %q, got %q", i, arg, cmd.Args[i])
		}
	}
}

func TestBuildCommand_Args(t *testing.T) {
	s := Spec{Name: "p", Args: []string{"sleep", "99"}}
	cmd := s.BuildCommand()

	if cmd == nil {
		t.Fatal("BuildCommand returned nil")
	}
	if !(cmd.Path == "sleep" || strings.HasSuffix(cmd.Path, "/sleep") || strings.HasSuffix(cmd.Path, "\\sleep.exe")) {
		t.Errorf("expected sleep binary, got %q", cmd.Path)
	}
	if len(cmd.Args) != 2 || cmd.Args[1] != "99" {
		t.Errorf("unexpected argv: %v", cmd.Args)
	}
}

func TestBuildCommand_ArgsTakesPrecedenceOverCommand(t *testing.T) {
	// Args wins over Command when both are somehow present (post-validation path)
	s := Spec{Name: "p", Args: []string{"sleep", "99"}, Command: "echo hi"}
	cmd := s.BuildCommand()
	if !(cmd.Path == "sleep" || strings.HasSuffix(cmd.Path, "/sleep") || strings.HasSuffix(cmd.Path, "\\sleep.exe")) {
		t.Errorf("expected Args to take precedence, got path %q", cmd.Path)
	}
}

func TestSpec_ValidateInstances(t *testing.T) {
	spec := Spec{Name: "web", Command: "true", Instances: MaxInstances}
	if err := spec.Validate(); err != nil {
		t.Fatalf("%d instances must be allowed: %v", spec.Instances, err)
	}
	spec.Instances++
	if err := spec.Validate(); err == nil || !strings.Contains(err.Error(), "instances") {
		t.Fatalf("%d instances must be refused, got %v", spec.Instances, err)
	}
}
