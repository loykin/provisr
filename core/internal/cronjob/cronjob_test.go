package cronjob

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
	"github.com/loykin/provisr/core/internal/job"
	"github.com/loykin/provisr/core/observability"
)

// fakeRunner stands in for the job manager. run decides what the n-th job does.
type fakeRunner struct {
	run func(ctx context.Context, n int) (job.JobStatus, error)

	mu      sync.Mutex
	specs   []job.Spec
	started []time.Time
	running int
	most    int
	deleted []string
}

func (f *fakeRunner) Run(ctx context.Context, spec job.Spec) (job.JobStatus, error) {
	f.mu.Lock()
	n := len(f.specs)
	f.specs = append(f.specs, spec)
	f.started = append(f.started, time.Now())
	f.running++
	f.most = max(f.most, f.running)
	f.mu.Unlock()
	defer func() {
		f.mu.Lock()
		defer f.mu.Unlock()
		f.running--
	}()
	return f.run(ctx, n)
}

func (f *fakeRunner) DeleteJob(name string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.deleted = append(f.deleted, name)
	return nil
}

func (f *fakeRunner) Observe(observability.Event) {}

func (f *fakeRunner) count() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.specs)
}

func succeed(context.Context, int) (job.JobStatus, error) {
	return job.JobStatus{Phase: job.JobPhaseSucceeded, Succeeded: 1}, nil
}

// lasts runs for d, and needs a while to end when it is canceled.
func lasts(d, toEnd time.Duration) func(context.Context, int) (job.JobStatus, error) {
	return func(ctx context.Context, _ int) (job.JobStatus, error) {
		select {
		case <-time.After(d):
			return succeed(ctx, 0)
		case <-ctx.Done():
			time.Sleep(toEnd)
			return job.JobStatus{Phase: job.JobPhaseFailed}, nil
		}
	}
}

func specWith(schedule string, policy ConcurrencyPolicy) CronJobSpec {
	return CronJobSpec{
		Name:              "c",
		Schedule:          schedule,
		ConcurrencyPolicy: string(policy),
		JobTemplate:       job.Spec{Name: "c", Command: "true"},
	}
}

// bubble runs f with a cronjob in virtual time, which starts at midnight UTC.
func bubble(t *testing.T, spec CronJobSpec, r *fakeRunner, f func(t *testing.T, m *Manager, c *CronJob)) {
	t.Helper()
	synctest.Test(t, func(t *testing.T) {
		m := NewManager(r)
		c, err := m.CreateCronJob(spec)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = m.Shutdown() }()
		f(t, m, c)
	})
}

func TestCronJob_FollowsSchedule(t *testing.T) {
	r := &fakeRunner{run: succeed}
	utc := "UTC"
	spec := specWith("*/10 * * * * *", "")
	spec.TimeZone = &utc
	bubble(t, spec, r, func(t *testing.T, _ *Manager, c *CronJob) {
		begin := time.Now()
		time.Sleep(35 * time.Second)
		if r.count() != 3 {
			t.Fatalf("%d runs", r.count())
		}
		for i, at := range r.started {
			if want := time.Duration(i+1) * 10 * time.Second; at.Sub(begin) != want {
				t.Errorf("run %d after %s, want %s", i, at.Sub(begin), want)
			}
		}
		if err := c.Suspend(); err != nil || c.IsScheduled() {
			t.Errorf("suspended: %v, scheduled %v", err, c.IsScheduled())
		}
		time.Sleep(time.Hour)
		if r.count() != 3 {
			t.Errorf("%d runs after an hour of suspension", r.count())
		}
		if err := c.Resume(); err != nil {
			t.Fatal(err)
		}
		time.Sleep(10 * time.Second)
		if r.count() != 4 {
			t.Errorf("%d runs after resuming", r.count())
		}
	})
}

func TestCronJob_TimeZone(t *testing.T) {
	seoul := "Asia/Seoul"
	spec := specWith("0 2 * * *", "")
	spec.TimeZone = &seoul
	bubble(t, spec, &fakeRunner{run: succeed}, func(t *testing.T, _ *Manager, c *CronJob) {
		if got := c.GetNextSchedule().UTC().Hour(); got != 17 {
			t.Errorf("2:00 in Seoul is %d:00 UTC", got)
		}
	})
}

func TestCronJob_ConcurrencyPolicies(t *testing.T) {
	for _, tc := range []struct {
		policy     ConcurrencyPolicy
		runs, most int
	}{
		{ConcurrencyPolicyAllow, 4, 3},   // at 10, 20, 30, 40; each takes 25
		{ConcurrencyPolicyForbid, 2, 1},  // at 10 and 40
		{ConcurrencyPolicyReplace, 4, 1}, // at 10, 24, 34, 44
	} {
		r := &fakeRunner{run: lasts(25*time.Second, 4*time.Second)}
		bubble(t, specWith("@every 10s", tc.policy), r, func(t *testing.T, _ *Manager, _ *CronJob) {
			time.Sleep(45 * time.Second)
			if r.count() != tc.runs || r.most != tc.most {
				t.Errorf("%s: %d runs, %d at once; want %d, %d", tc.policy, r.count(), r.most, tc.runs, tc.most)
			}
		})
	}
}

func TestCronJob_TriggerSaysWhenItIsSkipped(t *testing.T) {
	r := &fakeRunner{run: lasts(time.Minute, 0)}
	bubble(t, specWith("@every 1h", ConcurrencyPolicyForbid), r, func(t *testing.T, _ *Manager, c *CronJob) {
		if err := c.TriggerNow(); err != nil {
			t.Error(err)
		}
		if err := c.TriggerNow(); err == nil {
			t.Error("no error although the policy forbids it")
		}
	})
}

func TestCronJob_ReplaceNeverRunsTwoAtOnce(t *testing.T) {
	r := &fakeRunner{run: func(ctx context.Context, n int) (job.JobStatus, error) {
		<-ctx.Done()
		return job.JobStatus{Phase: job.JobPhaseFailed}, fmt.Errorf("process %d: %w", n, instance.ErrStillRunning)
	}}
	spec := specWith("@every 1h", ConcurrencyPolicyReplace)
	limit := int32(5)
	spec.FailedJobsHistoryLimit = &limit
	bubble(t, spec, r, func(t *testing.T, _ *Manager, c *CronJob) {
		_, _ = c.TriggerNow(), c.TriggerNow()
		synctest.Wait()
		history := c.GetHistory()
		if r.count() != 1 || len(history) != 2 || !strings.Contains(history[1].Reason, "Not started") {
			t.Errorf("%d runs, history %+v", r.count(), history)
		}
	})
}

func TestCronJob_StartingDeadline(t *testing.T) {
	for _, tc := range []struct {
		deadline int64
		runs     int
	}{{3, 1}, {5, 2}} {
		r := &fakeRunner{run: lasts(time.Hour, 4*time.Second)}
		spec := specWith("@every 24h", ConcurrencyPolicyReplace)
		spec.StartingDeadlineSeconds = &tc.deadline
		bubble(t, spec, r, func(t *testing.T, _ *Manager, c *CronJob) {
			_, _ = c.TriggerNow(), c.TriggerNow() // the second one has to wait 4 seconds
			time.Sleep(10 * time.Second)
			if r.count() != tc.runs {
				t.Errorf("deadline %ds: %d runs, want %d", tc.deadline, r.count(), tc.runs)
			}
		})
	}
}

func TestCronJob_HistoryTellsTheTruth(t *testing.T) {
	r := &fakeRunner{run: func(ctx context.Context, n int) (job.JobStatus, error) {
		switch n {
		case 0: // one of two completions, then failed
			return job.JobStatus{Phase: job.JobPhaseFailed, Succeeded: 1, Conditions: []job.Condition{
				{Type: job.ConditionFailed, Message: "backoff limit"},
			}}, nil
		case 1:
			return job.JobStatus{}, errors.New("name is taken")
		default:
			return succeed(ctx, n)
		}
	}}
	spec := specWith("@every 1h", "")
	limit := int32(2)
	spec.FailedJobsHistoryLimit, spec.SuccessfulJobsHistoryLimit = &limit, &limit
	bubble(t, spec, r, func(t *testing.T, _ *Manager, c *CronJob) {
		for range 5 { // all in the same second
			if err := c.TriggerNow(); err != nil {
				t.Fatal(err)
			}
			synctest.Wait()
		}
		var got []string
		names := map[string]bool{}
		for _, h := range c.GetHistory() {
			got = append(got, string(h.Status)+": "+h.Reason)
			names[h.Name] = true
		}
		want := []string{"Failed: backoff limit", "Failed: name is taken", "Succeeded: Job completed successfully", "Succeeded: Job completed successfully"}
		if !slices.Equal(got, want) || len(names) != 4 {
			t.Errorf("history %q, names %v", got, names)
		}
		if want := []string{r.specs[2].Name}; !slices.Equal(r.deleted, want) {
			t.Errorf("deleted %v, want %v", r.deleted, want)
		}
	})
}

func TestManager_UpdateKeepsRunningJobAndHistory(t *testing.T) {
	r := &fakeRunner{run: lasts(time.Minute, 0)}
	bubble(t, specWith("@every 1h", ""), r, func(t *testing.T, m *Manager, c *CronJob) {
		_ = c.TriggerNow()
		time.Sleep(2 * time.Minute)
		_ = c.TriggerNow()

		for name, change := range map[string]func(*CronJobSpec){
			"schedule": func(s *CronJobSpec) { s.Schedule = "nonsense" },
			"policy":   func(s *CronJobSpec) { s.ConcurrencyPolicy = "bogus" },
			"command":  func(s *CronJobSpec) { s.JobTemplate.Command = "" },
			"zone":     func(s *CronJobSpec) { zone := "Nowhere/Town"; s.TimeZone = &zone },
			"name":     func(s *CronJobSpec) { s.Name = "d" },
		} {
			spec, next := c.GetSpec(), c.GetNextSchedule()
			change(&spec)
			if err := m.UpdateCronJob("c", spec); err == nil {
				t.Errorf("bad %s was accepted", name)
			}
			if c.GetSpec().Schedule != "@every 1h" || !c.GetNextSchedule().Equal(next) {
				t.Errorf("bad %s changed something", name)
			}
		}

		spec := c.GetSpec()
		spec.Schedule, spec.JobTemplate.Command = "@every 10m", "new"
		if err := m.UpdateCronJob("c", spec); err != nil {
			t.Fatal(err)
		}
		if len(c.GetHistory()) != 1 || len(c.GetStatus().Active) != 1 {
			t.Errorf("history %d, active %d", len(c.GetHistory()), len(c.GetStatus().Active))
		}
		time.Sleep(10*time.Minute + time.Second)
		if h := c.GetHistory(); len(h) != 2 || h[1].Status != job.JobPhaseSucceeded {
			t.Errorf("the running job did not finish: %+v", h)
		}
		if r.count() != 3 || r.specs[2].Command != "new" {
			t.Errorf("%d runs", r.count())
		}
	})
}

func TestManager_DeleteWaitsWithoutBlocking(t *testing.T) {
	r := &fakeRunner{run: lasts(time.Hour, 5*time.Second)}
	bubble(t, specWith("@every 10m", ""), r, func(t *testing.T, m *Manager, c *CronJob) {
		_ = c.TriggerNow()
		if err := c.Suspend(); err != nil {
			t.Fatal(err)
		}
		begin := time.Now()
		deleted := make(chan error, 1)
		go func() { deleted <- m.DeleteCronJob("c") }()
		synctest.Wait()
		if st := m.GetCronJobStatus(); len(st["c"].Active) != 1 || time.Since(begin) != 0 {
			t.Errorf("status %+v after %s", st, time.Since(begin))
		}
		if err := c.TriggerNow(); err == nil || time.Since(begin) != 0 {
			t.Errorf("trigger during the delete: %v after %s", err, time.Since(begin))
		}
		if err := <-deleted; err != nil || time.Since(begin) != 5*time.Second {
			t.Errorf("%v after %s", err, time.Since(begin))
		}
		if r.running != 0 || len(r.deleted) != 1 {
			t.Errorf("%d running, deleted %v", r.running, r.deleted)
		}
		time.Sleep(time.Hour)
		if r.count() != 1 {
			t.Errorf("%d runs", r.count())
		}
	})
}

func TestManager_DeleteReportsProcessThatDoesNotEnd(t *testing.T) {
	r := &fakeRunner{run: func(ctx context.Context, _ int) (job.JobStatus, error) {
		<-ctx.Done()
		return job.JobStatus{Phase: job.JobPhaseFailed}, instance.ErrStillRunning
	}}
	bubble(t, specWith("@every 1h", ""), r, func(t *testing.T, m *Manager, c *CronJob) {
		_ = c.TriggerNow()
		if err := m.DeleteCronJob("c"); !errors.Is(err, instance.ErrStillRunning) {
			t.Errorf("DeleteCronJob: %v", err)
		}
		if _, ok := m.GetCronJob("c"); ok {
			t.Error("still there")
		}
	})
}
