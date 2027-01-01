package process

import (
	"context"
	"fmt"
	"os/exec"
	"strings"
	"time"

	"github.com/loykin/provisr/core/internal/command"
	"github.com/loykin/provisr/core/internal/detector"
	"github.com/loykin/provisr/core/internal/logger"
)

// DetectorConfig represents a detector configuration that can be parsed from config files
type DetectorConfig struct {
	Type    string `json:"type" mapstructure:"type"`
	Path    string `json:"path" mapstructure:"path"`
	Command string `json:"command" mapstructure:"command"`
}

// Spec describes a process to be managed.
// All logging is now handled through slog-based structured logging.
type Spec struct {
	Name            string              `json:"name" mapstructure:"name"`
	Command         string              `json:"command" mapstructure:"command"`                   // command to start the process (shell string); mutually exclusive with Args
	Args            []string            `json:"args" mapstructure:"args"`                         // command as argv slice; when set, Command is ignored and no shell is invoked
	WorkDir         string              `json:"work_dir" mapstructure:"work_dir"`                 // optional working dir
	Env             []string            `json:"env" mapstructure:"env"`                           // optional extra env
	PIDFile         string              `json:"pid_file" mapstructure:"pid_file"`                 // optional pidfile path; if set a PIDFileDetector will be used
	Priority        int                 `json:"priority" mapstructure:"priority"`                 // startup priority (lower numbers start first, default 0)
	RetryCount      uint32              `json:"retry_count" mapstructure:"retry_count"`           // number of retries on start failure
	RetryInterval   time.Duration       `json:"retry_interval" mapstructure:"retry_interval"`     // interval between retries
	StartDuration   time.Duration       `json:"start_duration" mapstructure:"start_duration"`     // minimum time the process must stay up to be considered started
	AutoRestart     bool                `json:"auto_restart" mapstructure:"auto_restart"`         // restart automatically if the process dies unexpectedly
	RestartInterval time.Duration       `json:"restart_interval" mapstructure:"restart_interval"` // wait before attempting an auto-restart
	Instances       int                 `json:"instances" mapstructure:"instances"`               // number of instances to run concurrently (default 1)
	Detached        bool                `json:"detached" mapstructure:"detached"`                 // run in detached mode
	DependsOn       []string            `json:"depends_on,omitempty" mapstructure:"depends_on"`   // processes that must be running before this process starts
	Detectors       []detector.Detector `json:"-" mapstructure:"-"`                               // excluded from mapstructure
	DetectorConfigs []DetectorConfig    `json:"detectors" mapstructure:"detectors"`               // for config parsing
	Log             logger.Config       `json:"log" mapstructure:"log"`                           // unified slog-based logging configuration
	Lifecycle       LifecycleHooks      `json:"lifecycle" mapstructure:"lifecycle"`               // lifecycle hooks for pre/post operations

	// InlineConfig marks a spec declared directly in the main config file's
	// `[[processes]]` array, as opposed to a file in the programs directory
	// or a process registered at runtime through the HTTP API. Set only by
	// config.LoadConfig; excluded from JSON/mapstructure so an API request
	// body or a hand-authored program file can never set it themselves. The
	// HTTP router refuses update/unregister when this is true — there is no
	// file it could safely rewrite or delete, only the main config file.
	InlineConfig bool `json:"-" mapstructure:"-"`
}

// MaxInstances is the most instances one spec may ask for. The number comes from
// requests and files, and every instance costs a process and memory.
const MaxInstances = 1000

// Validate enforces Spec invariants.
func (s *Spec) Validate() error {
	if s.Instances > MaxInstances {
		return fmt.Errorf("process %q: instances must not exceed %d, got %d", s.Name, MaxInstances, s.Instances)
	}
	// Basic required fields
	if strings.TrimSpace(s.Name) == "" {
		return fmt.Errorf("process requires name")
	}
	if len(s.Args) == 0 && strings.TrimSpace(s.Command) == "" {
		return fmt.Errorf("process %q requires command or args", s.Name)
	}
	if len(s.Args) > 0 && strings.TrimSpace(s.Command) != "" {
		return fmt.Errorf("process %q: command and args are mutually exclusive", s.Name)
	}
	if len(s.Args) > 0 && s.Args[0] == "" {
		return fmt.Errorf("process %q: args[0] must not be empty", s.Name)
	}
	seenDependencies := make(map[string]struct{}, len(s.DependsOn))
	for _, dependency := range s.DependsOn {
		dependency = strings.TrimSpace(dependency)
		if dependency == "" {
			return fmt.Errorf("process %q: dependency name must not be empty", s.Name)
		}
		if dependency == s.Name {
			return fmt.Errorf("process %q: cannot depend on itself", s.Name)
		}
		if _, exists := seenDependencies[dependency]; exists {
			return fmt.Errorf("process %q: duplicate dependency %q", s.Name, dependency)
		}
		seenDependencies[dependency] = struct{}{}
	}
	// Detached mode must not configure file logging, because manager-supplied
	// writers may hold the child process via open fds. Enforce mutual exclusion.
	if s.Detached {
		if s.Log.File.Dir != "" || s.Log.File.StdoutPath != "" || s.Log.File.StderrPath != "" {
			return fmt.Errorf("process %q: detached=true cannot be combined with log outputs; remove log config for detached processes", s.Name)
		}
	}

	// Validate lifecycle hooks
	if err := s.Lifecycle.Validate(); err != nil {
		return fmt.Errorf("process %q: lifecycle validation failed: %w", s.Name, err)
	}

	return nil
}

// HasCommand reports whether the spec says what to run.
func (s *Spec) HasCommand() bool {
	return len(s.Args) > 0 || strings.TrimSpace(s.Command) != ""
}

func (s *Spec) DeepCopy() *Spec {
	if s == nil {
		return nil
	}

	copySpec := *s

	if s.Args != nil {
		copySpec.Args = append([]string(nil), s.Args...)
	}

	if s.Env != nil {
		copySpec.Env = append([]string(nil), s.Env...)
	}

	if s.DependsOn != nil {
		copySpec.DependsOn = append([]string(nil), s.DependsOn...)
	}

	// Copy DetectorConfigs slice
	if s.DetectorConfigs != nil {
		copySpec.DetectorConfigs = append([]DetectorConfig(nil), s.DetectorConfigs...)
	}

	// Copy lifecycle hooks
	copySpec.Lifecycle = s.Lifecycle.DeepCopy()

	copySpec.Log = *s.Log.DeepCopy()

	return &copySpec
}

// BuildCommand constructs an *exec.Cmd for the given spec. Args, when set, is
// executed without a shell; otherwise Command is executed as a command line.
func (s *Spec) BuildCommand() *exec.Cmd {
	if len(s.Args) > 0 {
		return command.Args(context.Background(), s.Args)
	}
	return command.Line(context.Background(), s.Command)
}
