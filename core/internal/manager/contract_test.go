package manager

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/loykin/provisr/core/internal/process"
	"github.com/loykin/provisr/core/internal/testproc"
)

// The tests in this file state what callers may rely on, identically on every
// OS. They use only the public behavior of Manager.

func specFor(name string, p testproc.Program) process.Spec {
	return process.Spec{Name: name, Args: p.Args(), Env: p.Env()}
}

func mustRegister(t *testing.T, m *Manager, spec process.Spec) {
	t.Helper()
	if err := m.Register(spec); err != nil {
		t.Fatalf("Register: %v", err)
	}
	t.Cleanup(func() { _ = m.Stop(spec.Name, time.Second) })
}

// waitingToRestart returns a manager whose crashing process is stopped and
// waiting for its next restart attempt.
func waitingToRestart(t *testing.T) (*Manager, testproc.Program) {
	t.Helper()
	p := testproc.New(t, testproc.Fail)
	m := NewManager()
	spec := specFor("crash", p)
	spec.AutoRestart = true
	spec.RestartInterval = 2 * time.Second
	mustRegister(t, m, spec)
	// The first restart ignores the interval; the one after it does not.
	p.WaitMarks(t, 2)
	if !waitUntilManagerState(t, m, spec.Name, "restarting", 5*time.Second) {
		t.Fatal("crashing process never reached restarting")
	}
	return m, p
}

func TestContract_StopWhileWaitingToRestart(t *testing.T) {
	t.Parallel()
	m, p := waitingToRestart(t)
	if err := m.Stop("crash", time.Second); err != nil {
		t.Fatalf("Stop: %v", err)
	}
	if st, _ := m.Status("crash"); st.State != "stopped" {
		t.Errorf("state = %q after Stop", st.State)
	}
	starts := p.Marks()
	time.Sleep(4 * time.Second)
	if got := p.Marks(); got != starts {
		t.Fatalf("process started %d more time(s) after Stop succeeded", got-starts)
	}
}

func TestContract_UnregisterWhileWaitingToRestart(t *testing.T) {
	t.Parallel()
	m, p := waitingToRestart(t)
	if err := m.Unregister("crash", time.Second); err != nil {
		t.Fatalf("Unregister: %v", err)
	}
	starts := p.Marks()
	time.Sleep(4 * time.Second)
	if got := p.Marks(); got != starts {
		t.Fatalf("process started %d more time(s) after it was unregistered", got-starts)
	}
}

func TestContract_StopEndsChildren(t *testing.T) {
	t.Parallel()
	p := testproc.New(t, testproc.Parent)
	m := NewManager()
	mustRegister(t, m, specFor("parent", p))
	p.WaitMarks(t, 2)
	if err := m.Stop("parent", 2*time.Second); err != nil {
		t.Fatalf("Stop: %v", err)
	}
	if p.Beating() {
		t.Fatal("child is still running after Stop succeeded")
	}
}

func TestContract_ChildrenEndWithTheirProcess(t *testing.T) {
	t.Parallel()
	p := testproc.New(t, testproc.OrphanFail)
	m := NewManager()
	mustRegister(t, m, specFor("orphan", p))
	p.WaitMarks(t, 1)
	time.Sleep(3 * time.Second)
	if p.Beating() {
		t.Fatal("child outlived the process that was registered")
	}
}

func TestContract_StopLetsProgramCleanUp(t *testing.T) {
	t.Parallel()
	p := testproc.New(t, testproc.Graceful)
	m := NewManager()
	mustRegister(t, m, specFor("graceful", p))
	p.WaitMarks(t, 1)
	if err := m.Stop("graceful", 5*time.Second); err != nil {
		t.Fatalf("Stop: %v", err)
	}
	if p.Marks() != 2 {
		t.Fatal("program was ended without being asked to terminate")
	}
}

func TestContract_ExitFailureIsReportedWhileChildHoldsOutput(t *testing.T) {
	t.Parallel()
	p := testproc.New(t, testproc.OrphanFail)
	m := NewManager()
	mustRegister(t, m, specFor("exit7", p))
	if !waitUntilManagerState(t, m, "exit7", "stopped", 5*time.Second) {
		t.Fatal("process never reached stopped")
	}
	st, err := m.Status("exit7")
	if err != nil {
		t.Fatalf("Status: %v", err)
	}
	if st.ExitErr == nil {
		t.Fatal("process exited with code 7 but no exit error is reported")
	}
}

// A reader must never see "not running" without the failure that caused it:
// that combination is what callers treat as success.
func TestContract_StatusNeverShowsFailureAsSuccess(t *testing.T) {
	t.Parallel()
	for i := 0; i < 20; i++ {
		p := testproc.New(t, testproc.Fail)
		m := NewManager()
		mustRegister(t, m, specFor("fail", p))
		for end := time.Now().Add(5 * time.Second); ; {
			st, err := m.Status("fail")
			if err != nil {
				t.Fatalf("Status: %v", err)
			}
			if !st.Running {
				if st.ExitErr == nil {
					t.Fatalf("run %d: failed process reported as stopped without an error: %+v", i, st)
				}
				break
			}
			if time.Now().After(end) {
				t.Fatal("process never stopped")
			}
		}
	}
}

func TestContract_RecoverDoesNotStartDeadProcess(t *testing.T) {
	t.Parallel()
	p := testproc.New(t, testproc.Once)
	spec := specFor("dead", p)
	spec.PIDFile = filepath.Join(t.TempDir(), "dead.pid")
	spec.AutoRestart = true
	if err := os.WriteFile(spec.PIDFile, []byte("2147483646\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	m := NewManager()
	t.Cleanup(func() { _ = m.Stop(spec.Name, time.Second) })
	if err := m.Recover(spec); err != nil {
		t.Fatalf("Recover: %v", err)
	}
	time.Sleep(3 * time.Second)
	if p.Marks() != 0 {
		t.Fatal("Recover led to a dead process being started")
	}
}

func TestContract_QuotedExecutablePathRuns(t *testing.T) {
	t.Parallel()
	p := testproc.New(t, testproc.Once)
	m := NewManager()
	// The redirection needs a shell on every OS.
	mustRegister(t, m, process.Spec{Name: "quoted", Command: p.Shell() + " 2>&1", Env: p.Env()})
	p.WaitMarks(t, 1)
}

func TestContract_QuotedHookCommandRuns(t *testing.T) {
	t.Parallel()
	p, hook := testproc.New(t, testproc.Once), testproc.New(t, testproc.Once)
	m := NewManager()
	spec := specFor("hooked", p)
	spec.Lifecycle.PreStart = []process.Hook{{Name: "quoted", Command: hook.Shell(), Env: hook.Env()}}
	mustRegister(t, m, spec)
	hook.WaitMarks(t, 1)
}

func TestContract_AsyncHookCompletes(t *testing.T) {
	t.Parallel()
	p, hook := testproc.New(t, testproc.Once), testproc.New(t, testproc.SleepOnce)
	m := NewManager()
	spec := specFor("async", p)
	spec.Lifecycle.PreStart = []process.Hook{{
		Name: "async", Command: hook.Path(), Env: hook.Env(),
		RunMode: process.RunModeAsync, Timeout: 10 * time.Second,
	}}
	mustRegister(t, m, spec)
	hook.WaitMarks(t, 1)
}

func TestContract_InstancesDoNotSharePIDFile(t *testing.T) {
	t.Parallel()
	p := testproc.New(t, testproc.Beat)
	dir := t.TempDir()
	spec := specFor("web", p)
	spec.Instances = 2
	spec.PIDFile = filepath.Join(dir, "web.pid")
	m := NewManager()
	t.Cleanup(func() { _ = m.StopAll("web-*", time.Second) })
	if err := m.RegisterN(spec); err != nil {
		t.Fatalf("RegisterN: %v", err)
	}
	files, err := filepath.Glob(filepath.Join(dir, "*.pid"))
	if err != nil {
		t.Fatal(err)
	}
	if len(files) != 2 {
		t.Fatalf("2 instances wrote %d PID file(s): %v", len(files), files)
	}
}

// Not parallel: it counts goroutines of the whole test binary.
func TestContract_UnregisterReleasesGoroutines(t *testing.T) {
	p := testproc.New(t, testproc.Once)
	m := NewManager()
	before := runtime.NumGoroutine()
	const rounds = 20
	for i := 0; i < rounds; i++ {
		if err := m.Register(specFor("short", p)); err != nil {
			t.Fatalf("Register: %v", err)
		}
		if err := m.Unregister("short", time.Second); err != nil {
			t.Fatalf("Unregister: %v", err)
		}
	}
	after := 0
	for end := time.Now().Add(3 * time.Second); time.Now().Before(end); time.Sleep(50 * time.Millisecond) {
		if after = runtime.NumGoroutine(); after < before+rounds/2 {
			return
		}
	}
	t.Fatalf("goroutines grew from %d to %d after %d register/unregister rounds", before, after, rounds)
}
