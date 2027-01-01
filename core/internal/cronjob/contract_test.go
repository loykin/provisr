package cronjob

import (
	"testing"
	"time"

	"github.com/loykin/provisr/core/internal/job"
	"github.com/loykin/provisr/core/internal/manager"
	"github.com/loykin/provisr/core/internal/testproc"
)

// The tests in this file state what callers may rely on after changing or
// deleting a cron job, using real jobs and processes.

func newCron(t *testing.T, p testproc.Program) (*Manager, *job.Manager, *CronJob) {
	t.Helper()
	processes := manager.NewManager()
	t.Cleanup(func() { _ = processes.StopAll("*", time.Second) })
	jobs := job.NewManager(processes)
	crons := NewManager(jobs)
	c, err := crons.CreateCronJob(CronJobSpec{
		Name:        "cron",
		Schedule:    "@every 1h",
		JobTemplate: job.Spec{Name: "cron", Args: p.Args(), Env: p.Env()},
	})
	if err != nil {
		t.Fatalf("CreateCronJob: %v", err)
	}
	return crons, jobs, c
}

func TestContract_DeletingSuspendedCronJobEndsItsJob(t *testing.T) {
	t.Parallel()
	p := testproc.New(t, testproc.Beat)
	crons, _, c := newCron(t, p)
	_ = c.TriggerNow()
	p.WaitMarks(t, 2)
	if err := crons.SuspendCronJob("cron"); err != nil {
		t.Fatalf("SuspendCronJob: %v", err)
	}
	if err := crons.DeleteCronJob("cron"); err != nil {
		t.Fatalf("DeleteCronJob: %v", err)
	}
	if p.Beating() {
		t.Fatal("process is still running after its cron job was deleted")
	}
}

func TestContract_DeletedCronJobStartsNothing(t *testing.T) {
	t.Parallel()
	p := testproc.New(t, testproc.Once)
	crons, _, c := newCron(t, p)
	if err := crons.DeleteCronJob("cron"); err != nil {
		t.Fatalf("DeleteCronJob: %v", err)
	}
	// A schedule or an API call that was already on its way ends up here.
	_ = c.TriggerNow()
	time.Sleep(time.Second)
	if p.Marks() != 0 {
		t.Fatal("deleted cron job started a job")
	}
}

func TestContract_FailedUpdateKeepsSchedule(t *testing.T) {
	t.Parallel()
	crons, _, c := newCron(t, testproc.New(t, testproc.Once))
	spec := c.GetSpec()
	spec.Schedule = "*/5 * * * * *"
	err := crons.UpdateCronJob("cron", spec)
	current, ok := crons.GetCronJob("cron")
	if !ok || !current.IsScheduled() {
		t.Fatalf("cron job is no longer scheduled after UpdateCronJob returned: %v", err)
	}
}

func TestContract_FinishedJobsFollowHistoryLimit(t *testing.T) {
	t.Parallel()
	p := testproc.New(t, testproc.Once)
	crons, jobs, c := newCron(t, p)
	spec := c.GetSpec()
	limit := int32(1)
	spec.SuccessfulJobsHistoryLimit = &limit
	if err := crons.UpdateCronJob("cron", spec); err != nil {
		t.Fatalf("UpdateCronJob: %v", err)
	}
	c, _ = crons.GetCronJob("cron")
	for run := 1; run <= 3; run++ {
		_ = c.TriggerNow()
		p.WaitMarks(t, run)
		time.Sleep(100 * time.Millisecond)
	}
	kept := 0
	for end := time.Now().Add(5 * time.Second); time.Now().Before(end); time.Sleep(100 * time.Millisecond) {
		if kept = len(jobs.ListJobs()); kept <= 1 {
			return
		}
	}
	t.Fatalf("%d finished jobs are kept with a history limit of 1", kept)
}
