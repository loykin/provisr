package manager

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/loykin/provisr/core/history"
	"github.com/loykin/provisr/core/internal/detector"
	"github.com/loykin/provisr/core/internal/process"
	"github.com/loykin/provisr/core/internal/testproc"
	"github.com/loykin/provisr/core/observability"
)

func inheritEnv(spec process.Spec) []string { return append(os.Environ(), spec.Env...) }

// NewSupervisor creates a supervisor without a Manager.
func NewSupervisor(spec process.Spec, envMerger func(process.Spec) []string) *Supervisor {
	return newSupervisor(spec, shared{
		envMerger: envMerger,
		emitter:   observability.NewEmitter(),
		history:   &recorder{},
		async:     newAsyncHooks(),
	})
}

func newTestSupervisor(t *testing.T, spec process.Spec) *Supervisor {
	t.Helper()
	s := NewSupervisor(spec, inheritEnv)
	t.Cleanup(func() { _ = s.Remove(0) })
	return s
}

func mustStart(t *testing.T, s *Supervisor) {
	t.Helper()
	if err := s.Start(s.GetSpec()); err != nil {
		t.Fatalf("Start: %v", err)
	}
}

func TestSupervisor_StopCutsSlowStart(t *testing.T) {
	t.Parallel()
	hook, p := testproc.New(t, testproc.Beat), testproc.New(t, testproc.Beat)
	spec := specFor("a", p)
	spec.Lifecycle.PreStart = []process.Hook{{Name: "slow", Command: hook.Shell(), Env: hook.Env()}}
	s := newTestSupervisor(t, spec)
	started := make(chan error, 1)
	go func() { started <- s.Start(spec) }()
	hook.WaitMarks(t, 1)
	if got := s.Status().State; got != "starting" {
		t.Errorf("state = %q during pre_start", got)
	}
	began := time.Now()
	if err := s.Stop(time.Second); err != nil {
		t.Fatalf("Stop: %v", err)
	}
	if took := time.Since(began); took > 5*time.Second {
		t.Errorf("Stop waited %v for the hook", took)
	}
	if err := <-started; err == nil {
		t.Error("Start reported success")
	}
	if hook.Beating() || p.Marks() != 0 {
		t.Error("hook or process runs after Stop")
	}
}

// A start that is accepted during a stop would leave the stop unanswered.
func TestSupervisor_StartDuringStopIsRefused(t *testing.T) {
	t.Parallel()
	p := testproc.New(t, testproc.Stubborn)
	s := newTestSupervisor(t, specFor("a", p))
	mustStart(t, s)
	p.WaitMarks(t, 1)
	stopped := make(chan error, 1)
	go func() { stopped <- s.Stop(time.Second) }()
	if !waitUntilState(t, s, "stopping", 5*time.Second) {
		t.Fatal("never stopping")
	}
	if err := s.Start(s.GetSpec()); err == nil {
		t.Error("Start was accepted")
	}
	if err := <-stopped; err != nil {
		t.Errorf("Stop: %v", err)
	}
}

func TestSupervisor_LaterStopCanShortenTheGrace(t *testing.T) {
	t.Parallel()
	p := testproc.New(t, testproc.Stubborn)
	s := newTestSupervisor(t, specFor("a", p))
	mustStart(t, s)
	p.WaitMarks(t, 1)
	first := make(chan error, 1)
	go func() { first <- s.Stop(time.Minute) }()
	if !waitUntilState(t, s, "stopping", 5*time.Second) {
		t.Fatal("never stopping")
	}
	began := time.Now()
	if err := s.Stop(0); err != nil {
		t.Fatal(err)
	}
	if err := <-first; err != nil {
		t.Fatal(err)
	}
	if took := time.Since(began); took > 10*time.Second {
		t.Errorf("took %v", took)
	}
}

func TestSupervisor_RetryCountLimitsFailedStarts(t *testing.T) {
	t.Parallel()
	p := testproc.New(t, testproc.Fail)
	spec := specFor("a", p)
	spec.AutoRestart, spec.StartDuration = true, 10*time.Second
	spec.RetryCount, spec.RetryInterval = 2, 50*time.Millisecond
	s := newTestSupervisor(t, spec)
	if err := s.Start(spec); err == nil {
		t.Fatal("Start reported success")
	}
	p.WaitMarks(t, 3)
	time.Sleep(time.Second)
	if got := p.Marks(); got != 3 {
		t.Errorf("started %d times, want 1 + 2 retries", got)
	}
	if st := s.Status(); st.State != "stopped" || st.ExitErr == nil {
		t.Errorf("Status = %+v", st)
	}
}

// The leader dies at once; its stubborn child takes seconds to clean up.
func TestSupervisor_DeadLeaderIsNotRunning(t *testing.T) {
	t.Parallel()
	spec := specFor("a", testproc.New(t, testproc.OrphanStubborn))
	spec.StartDuration = 2 * time.Second
	s := newTestSupervisor(t, spec)
	if err := s.Start(spec); err == nil {
		t.Error("Start reported success for a dead process")
	}
	if st := s.Status(); st.Running || st.State != "stopping" || st.ExitErr == nil {
		t.Errorf("Status = %+v", st)
	}
	if err := s.Stop(0); err != nil {
		t.Error(err)
	}
}

func TestSupervisor_OutputReachesLogAcrossRuns(t *testing.T) {
	t.Parallel()
	dir := filepath.Join(t.TempDir(), "logs")
	spec := specFor("a", testproc.New(t, testproc.Print))
	spec.Log.File.Dir = dir
	s := newTestSupervisor(t, spec)
	for range 2 {
		mustStart(t, s)
		if !waitUntilState(t, s, "stopped", 5*time.Second) {
			t.Fatal("did not end")
		}
		if err := s.Stop(0); err != nil { // the log is complete after the end was handled
			t.Fatal(err)
		}
	}
	for file, want := range map[string]string{"a.stdout.log": "outout", "a.stderr.log": "errerr"} {
		got, err := os.ReadFile(filepath.Join(dir, file))
		if err != nil || string(got) != want {
			t.Errorf("%s = %q, %v; want %q", file, got, err, want)
		}
	}
}

func TestSupervisor_PIDFileExistsWhileRunning(t *testing.T) {
	t.Parallel()
	p := testproc.New(t, testproc.Beat)
	spec := specFor("a", p)
	spec.PIDFile = filepath.Join(t.TempDir(), "run", "a.pid")
	s := newTestSupervisor(t, spec)
	mustStart(t, s)
	pid, _, _, err := process.ReadPIDFile(spec.PIDFile)
	if err != nil || pid != s.Status().PID {
		t.Fatalf("PID file: %d, %v", pid, err)
	}
	if err := s.Stop(time.Second); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(spec.PIDFile); !os.IsNotExist(err) {
		t.Errorf("PID file after Stop: %v", err)
	}
}

func TestManager_ShutdownLeavesOnlyDetached(t *testing.T) {
	t.Parallel()
	plain, detached := testproc.New(t, testproc.Beat), testproc.New(t, testproc.Beat)
	m := NewManager()
	spec := specFor("detached", detached)
	spec.Detached = true
	spec.PIDFile = filepath.Join(t.TempDir(), "d.pid")
	mustRegister(t, m, specFor("plain", plain))
	mustRegister(t, m, spec)
	plain.WaitMarks(t, 1)
	detached.WaitMarks(t, 1)
	if err := m.Shutdown(); err != nil {
		t.Fatal(err)
	}
	if plain.Beating() {
		t.Error("process survived")
	}
	if !detached.Beating() {
		t.Fatal("detached process was ended")
	}

	// The next provisr takes it over, and can end it.
	next := NewManager()
	if err := next.Recover(spec); err != nil {
		t.Fatal(err)
	}
	if st, _ := next.Status(spec.Name); !st.Running || st.State != "running" {
		t.Fatalf("Status = %+v", st)
	}
	if err := next.Stop(spec.Name, time.Second); err != nil {
		t.Fatal(err)
	}
	if detached.Beating() {
		t.Error("recovered process survived Stop")
	}
}

type aliveDetector struct{}

func (aliveDetector) Alive() (bool, error) { return true, nil }
func (aliveDetector) Describe() string     { return "test" }

func TestManager_RecoverReportsUncontrolledProcess(t *testing.T) {
	t.Parallel()
	m := NewManager()
	spec := process.Spec{Name: "a", Command: "x", Detectors: []detector.Detector{aliveDetector{}}}
	if err := m.Recover(spec); err == nil {
		t.Error("no error")
	}
	if st, err := m.Status("a"); err != nil || st.Running || st.State != "stopped" {
		t.Errorf("Status = %+v, %v", st, err)
	}
}

type eventLog struct {
	mu     sync.Mutex
	events []string
}

func (l *eventLog) Send(_ context.Context, e history.Event) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.events = append(l.events, string(e.Type)+":"+e.Record.LastStatus)
	return nil
}

func TestSupervisor_HistoryHasOneStopPerStart(t *testing.T) {
	t.Parallel()
	for mode, want := range map[testproc.Mode]string{
		testproc.Fail: "start:running stop:failed",
		testproc.Once: "start:running stop:stopped",
		testproc.Beat: "start:running stop:stopped",
	} {
		log := &eventLog{}
		p := testproc.New(t, mode)
		s := newTestSupervisor(t, specFor("a", p))
		s.history.set(log)
		mustStart(t, s)
		p.WaitMarks(t, 1)
		if mode != testproc.Beat && !waitUntilState(t, s, "stopped", 5*time.Second) {
			t.Fatal("did not end")
		}
		if err := s.Remove(time.Second); err != nil {
			t.Fatal(err)
		}
		s.history.close(time.Second)
		if got := strings.Join(log.events, " "); got != want {
			t.Errorf("%s: %q, want %q", mode, got, want)
		}
	}
}
