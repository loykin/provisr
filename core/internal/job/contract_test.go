package job

import (
	"testing"
	"time"

	"github.com/loykin/provisr/core/internal/manager"
	"github.com/loykin/provisr/core/internal/process"
	"github.com/loykin/provisr/core/internal/testproc"
)

// The tests in this file state what callers may rely on once a job has ended:
// how often its command ran, and that nothing of it is left running.

func ptr[T any](v T) *T { return &v }

func specFor(name string, p testproc.Program) Spec {
	return Spec{Name: name, Args: p.Args(), Env: p.Env()}
}

func newJobs(t *testing.T) (*Manager, *manager.Manager) {
	t.Helper()
	processes := manager.NewManager()
	t.Cleanup(func() { _ = processes.StopAll("*", time.Second) })
	return NewManager(processes), processes
}

func mustFinish(t *testing.T, jobs *Manager, spec Spec) *Job {
	t.Helper()
	j, err := jobs.CreateJob(spec)
	if err != nil {
		t.Fatalf("CreateJob: %v", err)
	}
	select {
	case <-j.Done():
	case <-time.After(20 * time.Second):
		t.Fatalf("job did not finish: %+v", j.GetStatus())
	}
	return j
}

func TestContract_SlowPreStartHookRunsCommandOnce(t *testing.T) {
	t.Parallel()
	p, hook := testproc.New(t, testproc.Once), testproc.New(t, testproc.Sleep)
	jobs, _ := newJobs(t)
	spec := specFor("slow-hook", p)
	spec.Lifecycle.PreStart = []process.Hook{{Name: "slow", Command: hook.Path(), Env: hook.Env()}}
	mustFinish(t, jobs, spec)
	time.Sleep(3 * time.Second)
	if got := p.Marks(); got != 1 {
		t.Fatalf("job with one completion ran its command %d times", got)
	}
}

func TestContract_DeletedJobLeavesNoProcess(t *testing.T) {
	t.Parallel()
	left := 0
	const rounds = 20
	for i := 0; i < rounds; i++ {
		p := testproc.New(t, testproc.Beat)
		jobs, processes := newJobs(t)
		if _, err := jobs.CreateJob(specFor("deleted", p)); err != nil {
			t.Fatalf("CreateJob: %v", err)
		}
		if err := jobs.DeleteJob("deleted"); err != nil {
			t.Fatalf("DeleteJob: %v", err)
		}
		time.Sleep(150 * time.Millisecond)
		statuses, err := processes.StatusAll("*")
		if err != nil {
			t.Fatalf("StatusAll: %v", err)
		}
		for _, st := range statuses {
			if st.Running {
				left++
			}
		}
	}
	if left != 0 {
		t.Fatalf("a process was running after DeleteJob succeeded in %d of %d rounds", left, rounds)
	}
}

func TestContract_DeadlineEndsProcess(t *testing.T) {
	t.Parallel()
	p := testproc.New(t, testproc.Beat)
	jobs, _ := newJobs(t)
	spec := specFor("deadline", p)
	spec.ActiveDeadlineSeconds = ptr(int64(1))
	j := mustFinish(t, jobs, spec)
	if got := j.GetStatus().Phase; got != JobPhaseFailed {
		t.Fatalf("phase = %s, want %s", got, JobPhaseFailed)
	}
	if p.Beating() {
		t.Fatal("process is still running after its job exceeded the deadline")
	}
}

func TestContract_BackoffLimitZeroRunsOnce(t *testing.T) {
	t.Parallel()
	for _, policy := range []RestartPolicy{RestartPolicyNever, RestartPolicyOnFailure} {
		t.Run(string(policy), func(t *testing.T) {
			t.Parallel()
			p := testproc.New(t, testproc.Fail)
			jobs, _ := newJobs(t)
			spec := specFor("no-retry", p)
			spec.RestartPolicy = string(policy)
			spec.BackoffLimit = ptr(int32(0))
			mustFinish(t, jobs, spec)
			time.Sleep(4 * time.Second)
			if got := p.Marks(); got != 1 {
				t.Fatalf("command ran %d times with a backoff limit of 0", got)
			}
		})
	}
}

func TestContract_ParallelismDoesNotExceedCompletions(t *testing.T) {
	t.Parallel()
	p := testproc.New(t, testproc.Once)
	jobs, _ := newJobs(t)
	spec := specFor("parallel", p)
	spec.Parallelism = ptr(int32(3))
	spec.Completions = ptr(int32(1))
	mustFinish(t, jobs, spec)
	if got := p.Marks(); got != 1 {
		t.Fatalf("job with one completion ran its command %d times", got)
	}
}
