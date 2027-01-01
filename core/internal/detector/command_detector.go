package detector

import (
	"context"
	"errors"
	"os/exec"

	"github.com/loykin/provisr/core/internal/command"
)

// CommandDetector runs a command that should succeed if the process is running.
type CommandDetector struct{ Command string }

func (d CommandDetector) Alive() (bool, error) {
	err := command.Line(context.Background(), d.Command).Run()
	if err == nil {
		return true, nil
	}
	var ee *exec.ExitError
	if errors.As(err, &ee) {
		// non-zero exit code means not alive
		return false, nil
	}
	return false, err
}

func (d CommandDetector) Describe() string { return "cmd:" + d.Command }
