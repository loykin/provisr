package manager

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/loykin/provisr/core/internal/process"
	"github.com/loykin/provisr/core/internal/testproc"
)

func run(t *testing.T, m *Manager, ctx context.Context, spec process.Spec) error {
	t.Helper()
	result := make(chan error, 1)
	go func() { result <- m.Run(ctx, spec) }()
	select {
	case err := <-result:
		if got := found(m, ""); got != "" {
			t.Errorf("still registered after Run: %q", got)
		}
		return err
	case <-time.After(20 * time.Second):
		t.Fatal("Run did not return")
		return nil
	}
}

func TestManager_RunReportsResult(t *testing.T) {
	t.Parallel()
	m := NewManager()
	once, fail := testproc.New(t, testproc.Once), testproc.New(t, testproc.Fail)
	if err := run(t, m, t.Context(), specFor("a", once)); err != nil || once.Marks() != 1 {
		t.Errorf("success: %v, ran %d times", err, once.Marks())
	}
	spec := specFor("a", fail)
	spec.AutoRestart = true // Run is once, whatever the spec says
	if err := run(t, m, t.Context(), spec); err == nil || fail.Marks() != 1 {
		t.Errorf("failure: %v, ran %d times", err, fail.Marks())
	}
}

func TestManager_RunCanceled(t *testing.T) {
	t.Parallel()
	m := NewManager()

	canceled, cancel := context.WithCancel(t.Context())
	cancel()
	p := testproc.New(t, testproc.Once)
	if err := run(t, m, canceled, specFor("a", p)); !errors.Is(err, context.Canceled) || p.Marks() != 0 {
		t.Errorf("canceled before: %v, ran %d times", err, p.Marks())
	}

	// Cancel at every moment of a start.
	for i := range 20 {
		p := testproc.New(t, testproc.Beat)
		ctx, cancel := context.WithTimeout(t.Context(), time.Duration(i)*3*time.Millisecond)
		err := run(t, m, ctx, specFor("a", p))
		cancel()
		if err == nil {
			t.Error("a canceled run succeeded")
		}
		if p.Beating() {
			t.Fatal("the process runs after Run returned")
		}
	}
}

// Somebody may stop the process of a job by hand. That is not a success, even if
// the program exits with 0 then.
func TestManager_RunStoppedByOthers(t *testing.T) {
	t.Parallel()
	m := NewManager()
	p := testproc.New(t, testproc.Graceful)
	go func() {
		p.WaitMarks(t, 1)
		_ = m.Stop("a", 5*time.Second)
	}()
	if err := run(t, m, t.Context(), specFor("a", p)); err == nil {
		t.Error("a stopped process counted as finished")
	}
}

func TestManager_PostStopRunsWhenProcessStopsForGood(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name    string
		restart bool
		want    bool
	}{{"once", false, true}, {"restarted", true, false}} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			m := NewManager()
			t.Cleanup(func() { _ = m.Shutdown() })
			p, hook := testproc.New(t, testproc.Once), testproc.New(t, testproc.Once)
			spec := specFor("a", p)
			spec.AutoRestart, spec.RestartInterval = tc.restart, 50*time.Millisecond
			spec.Lifecycle.PostStop = []process.Hook{{Name: "after", Command: hook.Path(), Env: hook.Env()}}
			mustRegister(t, m, spec)
			if tc.restart {
				p.WaitMarks(t, 3)
			} else {
				hook.WaitMarks(t, 1)
				time.Sleep(200 * time.Millisecond)
			}
			if got := hook.Marks(); got > 1 || (got == 1) != tc.want {
				t.Errorf("post_stop ran %d times", got)
			}
		})
	}
}

func TestManager_RunWaitsForPostStop(t *testing.T) {
	t.Parallel()
	m := NewManager()
	hook := testproc.New(t, testproc.SleepOnce)
	spec := specFor("a", testproc.New(t, testproc.Once))
	spec.Lifecycle.PostStop = []process.Hook{{Name: "verify", Command: hook.Path(), Env: hook.Env()}}
	if err := run(t, m, t.Context(), spec); err != nil || hook.Marks() != 1 {
		t.Errorf("%v, post_stop ran %d times before Run returned", err, hook.Marks())
	}
}
