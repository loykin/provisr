//go:build windows

package command

import (
	"context"
	"os/exec"
	"syscall"
)

// shellCommand passes the command line itself, because cmd does not undo the
// \" escaping that os/exec applies to arguments. With /s, cmd removes exactly
// the outer pair of quotes and keeps the script as written.
func shellCommand(ctx context.Context, script string) *exec.Cmd {
	cmd := Args(ctx, []string{"cmd", "/c", script})
	cmd.SysProcAttr = &syscall.SysProcAttr{CmdLine: `cmd /s /c "` + script + `"`}
	return cmd
}
