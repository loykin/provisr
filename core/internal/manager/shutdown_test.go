package manager

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/loykin/provisr/core/history"
	"github.com/loykin/provisr/core/internal/process"
	"github.com/loykin/provisr/core/internal/testproc"
)

// hangingSink is a history store that does not answer.
type hangingSink struct{}

func (hangingSink) Send(ctx context.Context, _ history.Event) error {
	<-ctx.Done()
	return ctx.Err()
}

func TestManager_HangingHistoryDoesNotDelayProcesses(t *testing.T) {
	t.Parallel()
	m, log := NewManager(), &eventLog{}
	m.SetHistorySinks(hangingSink{}, log)
	mustRegister(t, m, specFor("a", testproc.New(t, testproc.Beat)))
	began := time.Now()
	if err := m.Stop("a", time.Second); err != nil {
		t.Fatal(err)
	}
	if took := time.Since(began); took > 4*time.Second {
		t.Errorf("Stop took %v", took)
	}
	began = time.Now()
	if err := m.Shutdown(); err != nil {
		t.Fatal(err)
	}
	if took := time.Since(began); took > historyFlush+4*time.Second {
		t.Errorf("Shutdown took %v", took)
	}
	log.mu.Lock()
	defer log.mu.Unlock()
	if got := strings.Join(log.events, " "); got != "start:running stop:stopped" {
		t.Errorf("the other sink got %q", got)
	}
}

func TestRecorder_FullQueueLosesEventsInsteadOfWaiting(t *testing.T) {
	t.Parallel()
	r := &recorder{}
	r.set(hangingSink{})
	done := make(chan struct{})
	go func() {
		defer close(done)
		for range 2 * historyQueue {
			r.record(history.Event{})
		}
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("record waits")
	}
	began := time.Now()
	r.close(100 * time.Millisecond)
	if took := time.Since(began); took > 2*time.Second {
		t.Errorf("close took %v", took)
	}
	r.record(history.Event{}) // must not panic
}

func TestRecorder_ReplacedSinkGetsWhatWasRecorded(t *testing.T) {
	t.Parallel()
	r, log := &recorder{}, &eventLog{}
	r.set(log)
	for range 3 {
		r.record(history.Event{Type: history.EventStart})
	}
	old := r.outlets[0]
	r.set()
	<-old.done
	if len(log.events) != 3 {
		t.Errorf("got %d events", len(log.events))
	}
}

func TestManager_ShutdownEndsAsyncHooks(t *testing.T) {
	t.Parallel()
	m, hook := NewManager(), testproc.New(t, testproc.Beat)
	spec := specFor("a", testproc.New(t, testproc.Beat))
	spec.Lifecycle.PostStart = []process.Hook{{Name: "h", Command: hook.Shell(), Env: hook.Env(), RunMode: process.RunModeAsync}}
	mustRegister(t, m, spec)
	hook.WaitMarks(t, 1)
	// It may outlive its process, but not provisr.
	if err := m.Unregister("a", time.Second); err != nil {
		t.Fatal(err)
	}
	if !hook.Beating() {
		t.Error("the hook ended with its process")
	}
	if err := m.Shutdown(); err != nil {
		t.Fatal(err)
	}
	if hook.Beating() {
		t.Error("the hook runs after Shutdown")
	}
}

func TestManager_ShutdownLetsAsyncHooksFinish(t *testing.T) {
	t.Parallel()
	m, hook := NewManager(), testproc.New(t, testproc.Once)
	spec := specFor("a", testproc.New(t, testproc.Beat))
	spec.Lifecycle.PostStop = []process.Hook{{Name: "h", Command: hook.Shell(), Env: hook.Env(), RunMode: process.RunModeAsync}}
	mustRegister(t, m, spec)
	if err := m.Shutdown(); err != nil {
		t.Fatal(err)
	}
	if hook.Marks() == 0 {
		t.Error("post_stop hook was cut off")
	}
}

func TestManager_ShutdownIsFinal(t *testing.T) {
	t.Parallel()
	m := NewManager()
	known, late := testproc.New(t, testproc.Beat), testproc.New(t, testproc.Beat)
	mustRegister(t, m, specFor("known", known))
	if err := m.Shutdown(); err != nil {
		t.Fatal(err)
	}
	spec := specFor("late", late)
	for what, f := range map[string]func() error{
		"Register":    func() error { return m.Register(spec) },
		"RegisterN":   func() error { return m.RegisterN(spec) },
		"Recover":     func() error { return m.Recover(spec) },
		"ApplyConfig": func() error { return m.ApplyConfig([]process.Spec{spec}) },
		"Run":         func() error { return m.Run(t.Context(), spec) },
	} {
		if err := f(); !errors.Is(err, errShutdown) {
			t.Errorf("%s = %v", what, err)
		}
	}
	if err := m.Start("known"); err == nil {
		t.Error("Start works after Shutdown")
	}
	if late.Marks() != 0 || known.Beating() {
		t.Error("something runs after Shutdown")
	}
}

func TestManager_ShutdownInterruptsApplyConfig(t *testing.T) {
	t.Parallel()
	m := NewManager()
	first, second := testproc.New(t, testproc.Beat), testproc.New(t, testproc.Beat)
	a, b := specFor("a", first), specFor("b", second)
	a.StartDuration = time.Minute
	applied := make(chan error, 1)
	go func() { applied <- m.ApplyConfig([]process.Spec{a, b}) }()
	first.WaitMarks(t, 1)
	if err := m.Shutdown(); err != nil {
		t.Fatal(err)
	}
	if err := <-applied; err == nil {
		t.Error("ApplyConfig reported success")
	}
	if first.Beating() || second.Marks() != 0 {
		t.Error("something runs after Shutdown")
	}
}

// startOrder remembers in which order processes started.
type startOrder struct {
	mu    sync.Mutex
	names []string
}

func (o *startOrder) Send(_ context.Context, e history.Event) error {
	o.mu.Lock()
	defer o.mu.Unlock()
	if e.Type == history.EventStart {
		o.names = append(o.names, e.Record.Name)
	}
	return nil
}

func TestManager_ApplyConfigStartsByPriority(t *testing.T) {
	t.Parallel()
	m, order := NewManager(), &startOrder{}
	m.SetHistorySinks(order)
	var specs []process.Spec
	for name, priority := range map[string]int{"late": 20, "b": 10, "a": 10, "first": 1, "base": 30} {
		spec := specFor(name, testproc.New(t, testproc.Beat))
		spec.Priority = priority
		if name == "a" {
			spec.DependsOn = []string{"base"} // matters more than the priority
		}
		if name == "b" {
			spec.Instances = 2
		}
		specs = append(specs, spec)
	}
	if err := m.ApplyConfig(specs); err != nil {
		t.Fatal(err)
	}
	if err := m.Shutdown(); err != nil {
		t.Fatal(err)
	}
	if got := fmt.Sprint(order.names); got != "[first base a b-1 b-2 late]" {
		t.Errorf("order = %s", got)
	}
}

func TestManager_SharedDependencyIsStartedOnce(t *testing.T) {
	t.Parallel()
	m := NewManager()
	t.Cleanup(func() { _ = m.Shutdown() })
	db := testproc.New(t, testproc.Beat)
	spec := specFor("db", db)
	spec.StartDuration = 500 * time.Millisecond
	if err := m.Recover(spec); err != nil {
		t.Fatal(err)
	}
	const users = 5
	errs := make(chan error, users)
	for i := range users {
		user := specFor(fmt.Sprintf("user%d", i), testproc.New(t, testproc.Beat))
		user.DependsOn = []string{"db"}
		if err := m.Recover(user); err != nil {
			t.Fatal(err)
		}
	}
	for i := range users {
		go func() { errs <- m.Start(fmt.Sprintf("user%d", i)) }()
	}
	for range users {
		if err := <-errs; err != nil {
			t.Error(err)
		}
	}
}

func TestSupervisor_JoinedStartFailsTogether(t *testing.T) {
	t.Parallel()
	p := testproc.New(t, testproc.Beat)
	spec := specFor("a", p)
	spec.StartDuration = time.Minute
	s := newTestSupervisor(t, spec)
	errs := make(chan error, 2)
	go func() { errs <- s.Start(spec) }()
	p.WaitMarks(t, 1)
	go func() { errs <- s.EnsureRunning(spec) }()
	if err := s.Start(spec); err == nil || !strings.Contains(err.Error(), "already starting") {
		t.Errorf("second Start = %v", err)
	}
	time.Sleep(50 * time.Millisecond) // let EnsureRunning join
	if err := s.Stop(time.Second); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		select {
		case err := <-errs:
			if err == nil {
				t.Error("a stopped start reported success")
			}
		case <-time.After(5 * time.Second):
			t.Fatal("a start was never answered")
		}
	}
}
