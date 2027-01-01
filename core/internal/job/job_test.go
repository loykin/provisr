package job

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/loykin/provisr/core/internal/instance"
	"github.com/loykin/provisr/core/internal/process"
	"github.com/loykin/provisr/core/observability"
)

// runner stands in for the process manager. run decides what the n-th run does.
type runner struct {
	run func(ctx context.Context, n int) error

	mu         sync.Mutex
	names      []string
	running    map[string]bool
	most       int
	events     []observability.Kind
	duplicates int
}

func (r *runner) Run(ctx context.Context, spec process.Spec) error {
	r.mu.Lock()
	n := len(r.names)
	r.names = append(r.names, spec.Name)
	if r.running == nil {
		r.running = make(map[string]bool)
	}
	if r.running[spec.Name] {
		r.duplicates++
	}
	r.running[spec.Name] = true
	r.most = max(r.most, len(r.running))
	r.mu.Unlock()
	defer func() {
		r.mu.Lock()
		defer r.mu.Unlock()
		delete(r.running, spec.Name)
	}()
	return r.run(ctx, n)
}

func (r *runner) Observe(e observability.Event) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.events = append(r.events, e.Kind)
}

func takes(d time.Duration) func(context.Context, int) error {
	return func(ctx context.Context, _ int) error {
		select {
		case <-time.After(d):
			return nil
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}

func mustCreate(t *testing.T, m *Manager, spec Spec) *Job {
	t.Helper()
	spec.Command = "true"
	j, err := m.CreateJob(spec)
	if err != nil {
		t.Fatal(err)
	}
	return j
}

func reason(j *Job) string {
	for _, c := range j.GetStatus().Conditions {
		if c.Type == ConditionFailed {
			return c.Reason
		}
	}
	return ""
}

func TestJob_RunsNoMoreThanNeeded(t *testing.T) {
	for _, tc := range []struct{ parallelism, completions, most int32 }{{3, 1, 1}, {2, 5, 2}, {4, 4, 4}} {
		synctest.Test(t, func(t *testing.T) {
			r := &runner{run: takes(time.Minute)}
			j := mustCreate(t, NewManager(r), Spec{Name: "a", Parallelism: &tc.parallelism, Completions: &tc.completions})
			synctest.Wait()
			if st := j.GetStatus(); st.Active != tc.most || st.Phase != JobPhaseRunning {
				t.Errorf("%+v: status = %+v", tc, st)
			}
			<-j.Done()
			st := j.GetStatus()
			if st.Phase != JobPhaseSucceeded || st.Succeeded != tc.completions || st.Active != 0 || st.Failed != 0 {
				t.Errorf("%+v: status = %+v", tc, st)
			}
			if len(r.names) != int(tc.completions) || r.most != int(tc.most) || r.duplicates != 0 {
				t.Errorf("%+v: runs %v, at most %d at once, %d duplicates", tc, r.names, r.most, r.duplicates)
			}
		})
	}
}

func TestJob_IndexedRunsFailedNumberAgain(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := &runner{run: func(_ context.Context, n int) error {
			if n == 0 {
				return errors.New("failed")
			}
			return nil
		}}
		spec := Spec{Name: "a", Completions: ptr(int32(2)), CompletionMode: string(CompletionModeIndexed)}
		j := mustCreate(t, NewManager(r), spec)
		<-j.Done()
		if want := []string{"a-0", "a-0", "a-1"}; !slices.Equal(r.names, want) {
			t.Errorf("runs %v, want %v", r.names, want)
		}
	})
}

func TestJob_FailsAfterBackoffLimit(t *testing.T) {
	for _, policy := range []RestartPolicy{RestartPolicyNever, RestartPolicyOnFailure} {
		synctest.Test(t, func(t *testing.T) {
			r := &runner{run: func(_ context.Context, n int) error { return fmt.Errorf("broken %d", n) }}
			spec := Spec{Name: "a", BackoffLimit: ptr(int32(2)), RestartPolicy: string(policy)}
			begin := time.Now()
			j := mustCreate(t, NewManager(r), spec)
			<-j.Done()
			st := j.GetStatus()
			if len(r.names) != 3 || st.Failed != 3 || st.Active != 0 || reason(j) != "BackoffLimitExceeded" {
				t.Errorf("%s: runs %v, status %+v", policy, r.names, st)
			}
			if got := time.Since(begin); got != 2*retryDelay {
				t.Errorf("%s: took %s", policy, got)
			}
			if c := st.Conditions[len(st.Conditions)-1]; !strings.Contains(c.Message, "broken 2") {
				t.Errorf("%s: message %q does not say what failed", policy, c.Message)
			}
		})
	}
}

// A job is over when its processes are, not when they are asked to end.
func TestJob_DeadlineWaitsForProcesses(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := &runner{run: func(ctx context.Context, _ int) error {
			<-ctx.Done()
			time.Sleep(4 * time.Second)
			return ctx.Err()
		}}
		spec := Spec{Name: "a", ActiveDeadlineSeconds: ptr(int64(10)), Parallelism: ptr(int32(2)), Completions: ptr(int32(2))}
		j := mustCreate(t, NewManager(r), spec)
		time.Sleep(12 * time.Second)
		if st := j.GetStatus(); st.Phase != JobPhaseRunning || st.Active != 2 {
			t.Errorf("while they are ending: %+v", st)
		}
		<-j.Done()
		st := j.GetStatus()
		if st.Phase != JobPhaseFailed || st.Active != 0 || st.Failed != 0 || len(r.names) != 2 || reason(j) != "DeadlineExceeded" {
			t.Errorf("status %+v, runs %v", st, r.names)
		}
	})
}

func TestManager_ProcessThatDoesNotEnd(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := &runner{run: func(ctx context.Context, _ int) error {
			<-ctx.Done()
			return fmt.Errorf("process 7: %w", instance.ErrStillRunning)
		}}
		m := NewManager(r)
		old := mustCreate(t, m, Spec{Name: "a"})
		synctest.Wait()
		if err := m.UpdateJob("a", Spec{Name: "a", Command: "new"}); !errors.Is(err, instance.ErrStillRunning) {
			t.Errorf("UpdateJob: %v", err)
		}
		if j, _ := m.GetJob("a"); j != old || len(r.names) != 1 {
			t.Errorf("the new job was started: %v", r.names)
		}
		if err := m.DeleteJob("a"); !errors.Is(err, instance.ErrStillRunning) {
			t.Errorf("DeleteJob: %v", err)
		}
	})
}

func TestManager_ReadsDuringDelete(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := &runner{run: func(ctx context.Context, _ int) error {
			<-ctx.Done()
			time.Sleep(5 * time.Second)
			return ctx.Err()
		}}
		m := NewManager(r)
		mustCreate(t, m, Spec{Name: "a"})
		synctest.Wait()
		deleted := make(chan error, 1)
		go func() { deleted <- m.DeleteJob("a") }()
		synctest.Wait()
		begin := time.Now()
		if st := m.GetJobStatus(); len(st) != 1 || time.Since(begin) != 0 {
			t.Errorf("status %+v after %s", st, time.Since(begin))
		}
		if _, err := m.CreateJob(Spec{Name: "a", Command: "true"}); err == nil {
			t.Error("the name was given away during the delete")
		}
		if err := <-deleted; err != nil {
			t.Error(err)
		}
	})
}

func TestManager_TTLRemovesOnlyItsJob(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := &runner{run: takes(time.Second)}
		m := NewManager(r)
		spec := Spec{Name: "a", Command: "true", TTLSecondsAfterFinished: ptr(int32(10))}
		<-mustCreate(t, m, spec).Done()
		time.Sleep(9 * time.Second)
		if _, ok := m.GetJob("a"); !ok {
			t.Fatal("removed too early")
		}
		spec.TTLSecondsAfterFinished = nil
		if err := m.UpdateJob("a", spec); err != nil {
			t.Fatal(err)
		}
		time.Sleep(time.Hour)
		if _, ok := m.GetJob("a"); !ok {
			t.Error("the timer of the old job removed the new one")
		}

		spec.Name, spec.TTLSecondsAfterFinished = "b", ptr(int32(10))
		<-mustCreate(t, m, spec).Done()
		time.Sleep(11 * time.Second)
		if _, ok := m.GetJob("b"); ok {
			t.Error("still there after its TTL")
		}
	})
}

// Every started job is counted as deleted exactly once, or the number of active
// jobs in the metrics drifts.
func TestManager_EventsArePaired(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := &runner{run: takes(time.Minute)}
		m := NewManager(r)
		mustCreate(t, m, Spec{Name: "a"})
		if err := m.UpdateJob("a", Spec{Name: "a", Command: "true"}); err != nil {
			t.Fatal(err)
		}
		var deletes sync.WaitGroup
		for range 3 {
			deletes.Go(func() { _ = m.DeleteJob("a") })
		}
		deletes.Wait()
		want := []observability.Kind{observability.JobStarted, observability.JobDeleted, observability.JobStarted, observability.JobDeleted}
		if !slices.Equal(r.events, want) {
			t.Errorf("events %v", r.events)
		}
	})
}

func TestManager_ShutdownStopsAllAtOnce(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := &runner{run: func(ctx context.Context, _ int) error {
			<-ctx.Done()
			time.Sleep(5 * time.Second)
			return ctx.Err()
		}}
		m := NewManager(r)
		for _, name := range []string{"a", "b", "c"} {
			mustCreate(t, m, Spec{Name: name})
		}
		synctest.Wait()
		begin := time.Now()
		if err := m.Shutdown(); err != nil || time.Since(begin) != 5*time.Second {
			t.Errorf("%v after %s", err, time.Since(begin))
		}
		if _, err := m.CreateJob(Spec{Name: "d", Command: "true"}); err == nil {
			t.Error("a job was created after the shutdown")
		}
	})
}
