//go:build !windows

package command

import (
	"context"
	"os/exec"
)

func shellCommand(ctx context.Context, script string) *exec.Cmd {
	return Args(ctx, []string{"/bin/sh", "-c", script})
}
