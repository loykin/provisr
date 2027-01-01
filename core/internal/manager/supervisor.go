package manager

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/loykin/provisr/core/internal/instance"
	"github.com/loykin/provisr/core/internal/process"
	"github.com/loykin/provisr/core/observability"
)

const defaultRestartInterval = 3 * time.Second

var (
	errRemoved = errors.New("process is no longer managed")
	errStopped = errors.New("process was stopped while it was starting")
	errEnded   = errors.New("process was stopped before it was finished")
)

// phase is what the supervisor itself is doing. It is not the state of the
// process, which only the instance knows.
type phase int

const (
	idle     phase = iota
	starting       // pre_start hooks, start_duration
	stopping       // pre_stop hooks, the stop itself, post_stop hooks
)

// Supervisor keeps one named process the way its user wants it.
//
// It holds what the user wants and the latest instance, and derives everything
// else from them. Whatever happens, be it a command, the end of the process or
// of a hook, or the time to restart, decide looks at both and does the next
// thing. Only the loop goroutine writes; it never waits for anything slow.
type Supervisor struct {
	shared
	logs  *process.LogBuffer
	calls chan func()
	done  chan struct{}

	mu       sync.Mutex // the loop writes, everybody reads
	spec     process.Spec
	want     bool               // the user wants it to run
	current  *instance.Instance // the latest execution, running or ended
	phase    phase
	restarts uint32

	// The fields below belong to the loop.
	task          task
	starts, stops []chan error  // commands waiting for an answer
	waits         []chan error  // callers of Wait
	grace         time.Duration // shortest grace of the waiting stops
	killing       bool          // current.Stop was called
	settled       bool          // the end of current was dealt with
	announced     bool          // the start of current was recorded
	lastAttempt   time.Time     // zero until the first automatic one
	failures      uint32        // starts that failed in a row
	shown         string        // state reported last
	removing      bool          // end the loop once the process is stopped
	leaving       bool          // end the loop and leave the process running
	files         logFiles
}

// shared is what the supervisors of a Manager have in common.
type shared struct {
	envMerger func(process.Spec) []string
	emitter   *observability.Emitter
	history   *recorder
	async     *asyncHooks
}

// task is the one slow thing going on, in a goroutine of its own.
type task struct {
	result chan error // nil when there is none
	cancel context.CancelFunc
	then   func(error)
}

// newSupervisor creates a supervisor for a process that does not run yet.
func newSupervisor(spec process.Spec, shared shared) *Supervisor {
	s := &Supervisor{
		shared:  shared,
		logs:    process.NewLogBuffer(0),
		calls:   make(chan func()),
		done:    make(chan struct{}),
		spec:    spec,
		settled: true,
		shown:   "stopped",
	}
	go s.loop()
	return s
}

// Start runs spec and returns once it is up, including its post_start hooks.
// It fails if the process is starting or running already.
func (s *Supervisor) Start(spec process.Spec) error {
	_, err := s.start(spec, false)
	return err
}

// EnsureRunning is Start for those who only need the process, such as one that
// depends on it: a start that is already going on is waited for, and a process
// that runs is left alone.
func (s *Supervisor) EnsureRunning(spec process.Spec) error {
	_, err := s.start(spec, true)
	return err
}

// start also reports whether it is this call that made the process wanted. That
// holds even if it fails, as auto_restart then keeps trying.
func (s *Supervisor) start(spec process.Spec, join bool) (mine bool, err error) {
	err = s.call(func(reply chan error) {
		switch {
		case s.phase == starting && join:
			s.starts = append(s.starts, reply)
		case s.phase == starting:
			reply <- fmt.Errorf("process '%s' is already starting, please wait or stop first", s.spec.Name)
		case len(s.stops) > 0 || !s.want && !s.ended():
			// Accepting it would leave the waiting stop without an answer.
			reply <- fmt.Errorf("process '%s' is currently stopping, please wait for stop to complete", s.spec.Name)
		case s.alive() && join:
			reply <- nil
		case s.alive():
			reply <- fmt.Errorf("process '%s' is already running (PID: %d)", s.spec.Name, s.current.PID())
		default:
			mine = !s.want
			s.update(func() { s.spec, s.want = spec, true })
			s.failures, s.lastAttempt = 0, time.Time{}
			s.starts = append(s.starts, reply)
		}
	})
	return mine, err
}

// Wait returns once the process has ended and is not going to be started again,
// including its post_stop hooks. It returns nil if the process finished
// successfully, and an error if it failed or was stopped.
func (s *Supervisor) Wait() error {
	return s.call(func(reply chan error) { s.waits = append(s.waits, reply) })
}

// Stop ends the process and its children, by force after wait. On an error the
// process still runs; it is not restarted, and Stop can be called again.
func (s *Supervisor) Stop(wait time.Duration) error {
	return s.call(func(reply chan error) { s.requestStop(wait, reply) })
}

// Remove stops the process and ends the supervisor.
func (s *Supervisor) Remove(wait time.Duration) error {
	return s.end(func(reply chan error) {
		s.removing = true
		s.requestStop(wait, reply)
	})
}

// Shutdown is Remove for when provisr itself ends: a detached process is left
// running, to be recovered later.
func (s *Supervisor) Shutdown(wait time.Duration) error {
	return s.end(func(reply chan error) {
		if s.spec.Detached && s.phase == idle && s.want && s.alive() {
			s.leaving = true
			s.stops = append(s.stops, reply)
			return
		}
		s.removing = true
		s.requestStop(wait, reply)
	})
}

// Recover takes over the process recorded in the PID file of spec and reports
// whether one is running. Without one the process counts as stopped. An error
// means that it could not be found out.
func (s *Supervisor) Recover(spec process.Spec) (running bool, err error) {
	err = s.call(func(reply chan error) {
		if s.phase != idle || s.task.result != nil || !s.ended() {
			running = s.alive()
			reply <- nil
			return
		}
		i, spec, err := findRunning(spec)
		if err != nil {
			reply <- err
			return
		}
		s.update(func() {
			s.spec, s.want = spec, i != nil
			if i != nil {
				s.current = i
			}
		})
		if i != nil {
			running = true
			s.settled, s.announced, s.killing = false, true, false
		}
		reply <- nil
	})
	return running, err
}

// wanted reports whether the user wants the process to run.
func (s *Supervisor) wanted() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.want
}

// GetSpec returns a copy of the current spec.
func (s *Supervisor) GetSpec() process.Spec {
	s.mu.Lock()
	defer s.mu.Unlock()
	return *s.spec.DeepCopy()
}

// LogsSince returns captured stdout/stderr lines since the given offset, plus
// the offset to pass as `since` on the next poll.
func (s *Supervisor) LogsSince(since uint64, limit int) ([]process.LogLine, uint64) {
	return s.logs.Since(since, limit)
}

// Status derives the public state. It changes nothing.
func (s *Supervisor) Status() process.Status {
	s.mu.Lock()
	defer s.mu.Unlock()

	status := process.Status{
		Name:        s.spec.Name,
		Restarts:    s.restarts,
		Provisioned: s.spec.InlineConfig,
	}
	if s.current != nil {
		status.PID = s.current.PID()
		status.StartedAt = s.current.StartedAt()
		if s.alive() {
			status.Running = s.phase != starting
			status.DetectedBy = "exec:pid"
		} else {
			exit := s.current.Exit()
			status.StoppedAt = exit.At
			status.ExitErr = exit.Err
		}
	}
	switch {
	case s.phase == starting:
		status.State = "starting"
	case s.phase == stopping || !s.ended() && !(s.want && s.alive()):
		status.State = "stopping"
	case s.alive():
		status.State = "running"
	case s.want && s.spec.AutoRestart:
		status.State = "restarting"
	default:
		status.State = "stopped"
	}
	return status
}

// alive reports whether the process itself runs, ended whether its group is
// gone as well.
func (s *Supervisor) alive() bool { return s.current != nil && !closed(s.current.Exited()) }
func (s *Supervisor) ended() bool { return s.current == nil || closed(s.current.Done()) }

func closed(c <-chan struct{}) bool {
	select {
	case <-c:
		return true
	default:
		return false
	}
}

func (s *Supervisor) update(f func()) {
	s.mu.Lock()
	defer s.mu.Unlock()
	f()
}

// call runs f in the loop and waits for the answer.
func (s *Supervisor) call(f func(reply chan error)) error {
	reply := make(chan error, 1)
	select {
	case s.calls <- func() { f(reply) }:
	case <-s.done:
		return errRemoved
	}
	select {
	case err := <-reply:
		return err
	case <-s.done:
	}
	// The last answers are given right before the loop ends.
	select {
	case err := <-reply:
		return err
	default:
		return errRemoved
	}
}

// end is call for commands that are already fulfilled once the loop has ended.
func (s *Supervisor) end(f func(reply chan error)) error {
	err := s.call(f)
	if errors.Is(err, errRemoved) {
		return nil
	}
	if err == nil {
		<-s.done
	}
	return err
}

func (s *Supervisor) requestStop(wait time.Duration, reply chan error) {
	s.update(func() { s.want = false })
	if len(s.stops) == 0 || wait < s.grace {
		s.grace = wait
	}
	s.stops = append(s.stops, reply)
	if s.killing && !s.ended() {
		// The instance follows the earliest deadline; the task reports the end.
		i := s.current
		go func() { _ = i.Stop(wait) }()
	}
}

func (s *Supervisor) loop() {
	defer close(s.done)
	retry := time.NewTimer(0)
	defer retry.Stop()

	for {
		var wake <-chan time.Time
		if at := s.decide(); !at.IsZero() {
			retry.Reset(time.Until(at))
			wake = retry.C
		}
		s.report()

		var ended <-chan struct{}
		if s.task.result == nil {
			if s.leaving || s.removing && !s.want && s.ended() {
				s.files.close()
				answer(&s.stops, nil)
				answer(&s.waits, s.result())
				return
			}
			if !s.settled {
				ended = s.current.Done()
			}
		}

		select {
		case f := <-s.calls:
			f()
		case err := <-s.task.result:
			t := s.task
			s.task = task{}
			t.cancel()
			t.then(err)
		case <-ended:
		case <-wake:
		}
	}
}

// decide does the next thing, if there is one. It is the only place that
// starts or stops anything. It returns when to look again, or zero.
func (s *Supervisor) decide() time.Time {
	var never time.Time

	if s.task.result != nil {
		if !s.want && s.phase != stopping {
			s.task.cancel() // it belongs to a start
		}
		return never
	}
	if !s.settled && s.ended() {
		s.settle()
		return never
	}
	if s.leaving {
		return never
	}

	if !s.want {
		answer(&s.starts, errStopped)
		switch {
		case !s.ended():
			if len(s.stops) > 0 {
				s.beginStop()
			}
		case !s.removing: // otherwise the loop answers when it ends
			answer(&s.stops, nil)
			answer(&s.waits, s.result())
		}
		return never
	}

	if !s.ended() {
		return never // running, or its children are being ended
	}
	if len(s.starts) == 0 {
		if !s.spec.AutoRestart {
			answer(&s.waits, s.result())
			return never
		}
		interval := s.spec.RestartInterval
		if s.failures > 0 && s.spec.RetryInterval > 0 {
			interval = s.spec.RetryInterval
		}
		if interval <= 0 {
			interval = defaultRestartInterval
		}
		if at := s.lastAttempt.Add(interval); time.Now().Before(at) {
			return at
		}
		s.lastAttempt = time.Now()
	}
	s.beginStart()
	return never
}

// do runs f outside the loop, and then inside it.
func (s *Supervisor) do(f func(context.Context) error, then func(error)) {
	ctx, cancel := context.WithCancel(context.Background())
	result := make(chan error, 1)
	s.task = task{result: result, cancel: cancel, then: then}
	go func() { result <- f(ctx) }()
}

func (s *Supervisor) beginStart() {
	spec, restart := s.spec, len(s.starts) == 0
	s.update(func() { s.phase = starting })

	s.do(func(ctx context.Context) error {
		if err := s.runHooks(ctx, spec, process.PhasePreStart); err != nil {
			return fmt.Errorf("pre_start hooks failed: %w", err)
		}
		return nil
	}, func(err error) {
		if err != nil || !s.want {
			s.startFailed(err)
			return
		}
		i, err := s.launch(spec)
		if err != nil {
			s.startFailed(fmt.Errorf("failed to start process: %w", err))
			return
		}
		s.update(func() { s.current = i })
		s.settled, s.announced, s.killing = false, false, false

		s.do(func(ctx context.Context) error {
			return stayUp(ctx, i, spec.StartDuration)
		}, func(err error) {
			if err != nil || !s.want {
				s.startFailed(err)
				return
			}
			s.failures, s.announced = 0, true
			s.update(func() {
				s.phase = idle
				if restart {
					s.restarts++
				}
			})
			s.do(func(ctx context.Context) error {
				s.recordStart(spec, i)
				return s.runHooks(ctx, spec, process.PhasePostStart)
			}, func(err error) {
				if err != nil {
					slog.Warn("post_start hooks failed, but process is running", "process", spec.Name, "error", err)
				}
				answer(&s.starts, nil)
			})
		})
	})
}

// startFailed ends an attempt. With auto_restart it is repeated, at most
// retry_count times if that is set.
func (s *Supervisor) startFailed(err error) {
	s.update(func() { s.phase = idle })
	if !s.want {
		answer(&s.starts, errStopped)
		return
	}
	answer(&s.starts, err)
	s.lastAttempt = time.Now()
	s.failures++
	if limit := s.spec.RetryCount; limit > 0 && s.failures > limit {
		slog.Warn("Giving up on process that does not start", "process", s.spec.Name, "attempts", s.failures, "error", err)
		s.update(func() { s.want = false })
	}
}

func stayUp(ctx context.Context, i *instance.Instance, d time.Duration) error {
	if d <= 0 {
		return nil
	}
	up := time.NewTimer(d)
	defer up.Stop()
	select {
	case <-up.C:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	case <-i.Exited():
		return fmt.Errorf("process exited before start duration %s", d)
	}
}

func (s *Supervisor) beginStop() {
	i, spec := s.current, s.spec
	s.update(func() { s.phase = stopping })

	s.do(func(ctx context.Context) error {
		return s.runHooks(ctx, spec, process.PhasePreStop)
	}, func(err error) {
		if err != nil {
			slog.Warn("pre_stop hooks failed, continuing with process stop", "process", spec.Name, "error", err)
		}
		s.killing = true
		grace := s.grace
		s.do(func(context.Context) error {
			return i.Stop(grace)
		}, func(err error) {
			if err != nil {
				s.removing = false
				s.update(func() { s.phase = idle })
				answer(&s.stops, fmt.Errorf("failed to stop process: %w", err))
			}
		})
	})
}

// result says how the latest execution ended. There is none when nothing ran,
// or when a detached process is left running.
func (s *Supervisor) result() error {
	if s.current == nil || s.killing || !s.ended() {
		return errEnded
	}
	return s.current.Exit().Err
}

// settle deals with the end of an execution, once for each. The post_stop hooks
// run when the process stops for good: it was asked to, or nothing restarts it.
func (s *Supervisor) settle() {
	i, spec, asked, announced := s.current, s.spec, s.killing, s.announced
	final := asked || announced && !spec.AutoRestart
	s.settled = true
	s.files.release()
	process.RemovePIDFile(spec.PIDFile)
	if final {
		s.update(func() { s.phase = stopping })
	}

	s.do(func(ctx context.Context) error {
		if announced {
			s.recordStop(spec, i, asked)
		}
		if !final {
			return nil
		}
		return s.runHooks(ctx, spec, process.PhasePostStop)
	}, func(err error) {
		if err != nil {
			slog.Warn("post_stop hooks failed", "process", spec.Name, "error", err)
		}
		s.update(func() { s.phase = idle })
	})
}

// report tells the observers about a changed state.
func (s *Supervisor) report() {
	status := s.Status()
	if status.State == s.shown {
		return
	}
	s.emitter.Emit(observability.Event{
		Kind: observability.ProcessStateChanged,
		Name: status.Name,
		From: s.shown,
		To:   status.State,
	})
	s.shown = status.State
}

func answer(waiting *[]chan error, err error) {
	for _, reply := range *waiting {
		reply <- err
	}
	*waiting = nil
}
