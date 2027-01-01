// Package instance represents one execution of a program, from start to end.
//
// An Instance is the only place where it is decided whether a process runs.
// Other packages receive its end through Exited and Done and read its result;
// they never probe a process or keep their own copy of its state.
//
// The end of the program itself is certain. Its children are ended through the
// grouping the OS offers; a child that left the group is out of reach.
package instance

import (
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os/exec"
	"time"
)

var (
	// ErrNotRunning means that the process to adopt has ended, or that its PID
	// now belongs to another process.
	ErrNotRunning = errors.New("process is not running")
	// ErrStillRunning means that a process did not end although it was killed.
	ErrStillRunning = errors.New("process is still running")
)

const (
	// orphanGrace is how long children may clean up after their process ended
	// on its own.
	orphanGrace = 5 * time.Second
	// killWait is how long a killed group may take to disappear.
	killWait = 2 * time.Second
	// groupPoll is how often the group is checked for remaining children, which
	// no OS reports reliably. It happens only between the end of the process
	// and the end of its group.
	groupPoll = 20 * time.Millisecond
)

// Exit is the result of an ended process.
type Exit struct {
	Known bool // false for an adopted process, whose result only its parent gets
	Code  int
	Err   error
	At    time.Time
}

// Options configures Launch.
type Options struct {
	// Stdout and Stderr receive the output. A nil writer discards it.
	Stdout, Stderr io.Writer
	// Detached separates the process from the terminal of this one.
	Detached bool
}

// Instance is one execution of a program.
type Instance struct {
	pid       int
	startedAt time.Time
	proc      osProcess
	output    *output
	stop      chan time.Duration
	exited    chan struct{}
	done      chan struct{}
	exit      Exit // written once, before exited is closed
}

// Launch starts cmd. It owns cmd from then on.
func Launch(cmd *exec.Cmd, o Options) (*Instance, error) {
	out, err := connectOutput(cmd, o.Stdout, o.Stderr)
	if err != nil {
		return nil, err
	}
	proc, err := launch(cmd, o.Detached)
	out.started()
	if err != nil {
		out.close(0)
		return nil, err
	}
	startedAt := time.Now()
	if info, err := inspect(cmd.Process.Pid); err == nil {
		startedAt = info.startedAt
	}
	return newInstance(cmd.Process.Pid, startedAt, proc, out), nil
}

// Adopt takes over a process started by an earlier run of provisr. startUnix
// is when it started, in Unix seconds; it tells the process apart from a later
// one with the same PID. Any error other than ErrNotRunning means that the
// process could not be examined, not that it is gone.
func Adopt(pid int, startUnix int64) (*Instance, error) {
	info, err := inspect(pid)
	if err != nil {
		return nil, fmt.Errorf("adopt process %d: %w", pid, err)
	}
	if info.ended || !info.startedIn(startUnix) {
		return nil, fmt.Errorf("adopt process %d: %w", pid, ErrNotRunning)
	}
	proc, err := adopt(pid, info)
	if err != nil {
		return nil, fmt.Errorf("adopt process %d: %w", pid, err)
	}
	return newInstance(pid, info.startedAt, proc, &output{}), nil
}

// Alive looks once at a process that provisr does not manage, for detectors. A
// startUnix of 0 accepts any process with that PID.
func Alive(pid int, startUnix int64) (bool, error) {
	info, err := inspect(pid)
	if errors.Is(err, ErrNotRunning) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return !info.ended && (startUnix == 0 || info.startedIn(startUnix)), nil
}

func newInstance(pid int, startedAt time.Time, proc osProcess, out *output) *Instance {
	i := &Instance{
		pid:       pid,
		startedAt: startedAt,
		proc:      proc,
		output:    out,
		stop:      make(chan time.Duration),
		exited:    make(chan struct{}),
		done:      make(chan struct{}),
	}
	go i.run()
	return i
}

// PID returns the process ID. After Done it may belong to another process.
func (i *Instance) PID() int { return i.pid }

// StartedAt returns when the process started, as the OS records it.
func (i *Instance) StartedAt() time.Time { return i.startedAt }

// Exited is closed once the process itself has ended. Its children may still be
// cleaning up.
func (i *Instance) Exited() <-chan struct{} { return i.exited }

// Done is closed once the process has ended, its group was cleaned up and its
// output was delivered.
func (i *Instance) Done() <-chan struct{} { return i.done }

// Exit returns the result. It blocks until Exited is closed.
func (i *Instance) Exit() Exit {
	<-i.exited
	return i.exit
}

// Stop asks the process and its group to terminate, kills what is left after
// grace, and returns nil once Done is closed. When several calls overlap, the
// earliest deadline counts. After ErrStillRunning it can be called again.
func (i *Instance) Stop(grace time.Duration) error {
	grace = max(grace, 0)
	select {
	case i.stop <- grace:
	case <-i.done:
		return nil
	}
	timeout := time.NewTimer(grace + killWait + outputWait + time.Second)
	defer timeout.Stop()
	select {
	case <-i.done:
		return nil
	case <-timeout.C:
		return fmt.Errorf("process %d: %w", i.pid, ErrStillRunning)
	}
}

// run owns the instance. Whether the process was stopped or ended on its own,
// it leaves through the same steps: ask the group to end, wait until it is
// empty, kill it at the deadline.
func (i *Instance) run() {
	exited := make(chan Exit, 1)
	go func() { exited <- i.proc.wait() }()

	var (
		ended    bool      // the process itself has ended
		deadline time.Time // when the group is killed; zero until it was asked to end
		killedAt time.Time
	)
	next := time.NewTimer(0)
	<-next.C
	defer next.Stop()

	endBy := func(grace time.Duration) {
		switch at := time.Now().Add(grace); {
		case deadline.IsZero():
			deadline = at
			if err := i.proc.terminate(); err != nil {
				slog.Debug("Process group was not asked to terminate", "pid", i.pid, "error", err)
			}
		case at.Before(deadline):
			deadline = at
		}
		next.Reset(0)
	}

	for {
		select {
		case i.exit = <-exited:
			ended = true
			close(i.exited)
			// An empty group must not be signaled: its number may be reused.
			if i.proc.groupEmpty() {
				i.finish()
				return
			}
			endBy(orphanGrace)

		case grace := <-i.stop:
			endBy(grace)

		case <-next.C:
			now := time.Now()
			if ended {
				if i.proc.groupEmpty() {
					i.finish()
					return
				}
				if !killedAt.IsZero() && now.Sub(killedAt) >= killWait {
					slog.Warn("Process ended but some of its children did not", "pid", i.pid)
					i.finish()
					return
				}
			}
			if now.Before(deadline) {
				if ended {
					next.Reset(groupPoll)
				} else {
					next.Reset(deadline.Sub(now))
				}
				continue
			}
			if !ended || killedAt.IsZero() {
				if err := i.proc.kill(); err != nil {
					slog.Warn("Failed to kill process group", "pid", i.pid, "error", err)
				}
			}
			if killedAt.IsZero() {
				killedAt = now
			}
			if ended {
				next.Reset(groupPoll)
			}
		}
	}
}

func (i *Instance) finish() {
	i.output.close(outputWait)
	i.proc.release()
	close(i.done)
}
