//go:build !windows

package instance

import (
	"errors"
	"os/exec"
	"syscall"
	"time"
)

// adoptedPoll is how often an adopted process is looked up. Only its parent
// would be told about its end.
const adoptedPoll = time.Second

// group is a process group, named by the PID of the process that leads it.
type group int

func (g group) terminate() error { return syscall.Kill(-int(g), syscall.SIGTERM) }
func (g group) kill() error      { return syscall.Kill(-int(g), syscall.SIGKILL) }
func (g group) groupEmpty() bool { return errors.Is(syscall.Kill(-int(g), 0), syscall.ESRCH) }
func (g group) release()         {}

type launched struct {
	group
	cmd *exec.Cmd
}

func launch(cmd *exec.Cmd, detached bool) (osProcess, error) {
	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{}
	}
	// A new session also starts a new group.
	cmd.SysProcAttr.Setsid = detached
	cmd.SysProcAttr.Setpgid = !detached
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	return launched{group: group(cmd.Process.Pid), cmd: cmd}, nil
}

func (p launched) wait() Exit {
	err := p.cmd.Wait()
	return Exit{Known: true, Code: p.cmd.ProcessState.ExitCode(), Err: err, At: time.Now()}
}

type adopted struct {
	group
	id uint64
}

func adopt(pid int, info processInfo) (osProcess, error) {
	leader, err := syscall.Getpgid(pid)
	if errors.Is(err, syscall.ESRCH) {
		return nil, ErrNotRunning
	}
	if err != nil {
		return nil, err
	}
	if leader != pid {
		return nil, errors.New("it does not lead its process group, so provisr did not start it")
	}
	return adopted{group: group(pid), id: info.id}, nil
}

func (p adopted) wait() Exit {
	for {
		info, err := inspect(int(p.group))
		if errors.Is(err, ErrNotRunning) || err == nil && (info.ended || info.id != p.id) {
			return Exit{At: time.Now()}
		}
		time.Sleep(adoptedPoll)
	}
}
