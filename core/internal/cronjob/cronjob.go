package cronjob

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"sync"
	"time"

	"github.com/loykin/provisr/core/internal/instance"
	"github.com/loykin/provisr/core/internal/job"
	"github.com/loykin/provisr/core/observability"
)

var errDeleted = errors.New("cronjob is no longer managed")

// CronJob runs a job again and again on a schedule.
//
// One goroutine deals with the schedule, with commands and with finished jobs,
// one after the other. It is over only when all of its jobs are.
type CronJob struct {
	jobs    JobRunner
	ctx     context.Context
	cancel  context.CancelFunc
	calls   chan call
	results chan result
	done    chan struct{}

	mu             sync.RWMutex // the goroutine writes, everybody reads
	spec           CronJobSpec
	next           time.Time // zero while suspended
	runs           []*run    // jobs that are not over, oldest first
	history        []*JobHistoryEntry
	lastSchedule   *time.Time
	lastSuccessful *time.Time
	left           error // processes that did not end when the cronjob was stopped

	// The fields below belong to the goroutine.
	timetable timetable
	waiting   *time.Time // when the run that replaces all others was due
	lastID    int64
}

// run is a job that is not over yet.
type run struct {
	name     string
	started  time.Time
	cancel   context.CancelFunc
	replaced bool
}

type result struct {
	*run
	status job.JobStatus
	err    error
}

type call struct {
	f     func() error
	reply chan error
}

// JobHistoryEntry represents a completed job in the history
type JobHistoryEntry struct {
	Name           string
	StartTime      time.Time
	CompletionTime *time.Time
	Status         job.JobPhase
	Reason         string
}

// NewCronJob validates spec and starts its schedule.
func NewCronJob(spec CronJobSpec, jobs JobRunner) (*CronJob, error) {
	spec.GetDefaults()
	if err := spec.Validate(); err != nil {
		return nil, err
	}
	timetable, err := spec.timetable()
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithCancel(context.Background())
	c := &CronJob{
		jobs:      jobs,
		ctx:       ctx,
		cancel:    cancel,
		calls:     make(chan call),
		results:   make(chan result),
		done:      make(chan struct{}),
		spec:      spec,
		timetable: timetable,
	}
	c.plan(time.Now())
	go c.loop()
	return c, nil
}

// Update changes the spec. Jobs that are running finish with the old one.
func (c *CronJob) Update(spec CronJobSpec) error {
	spec.GetDefaults()
	if err := spec.Validate(); err != nil {
		return err
	}
	timetable, err := spec.timetable()
	if err != nil {
		return err
	}
	return c.call(func() error {
		c.timetable = timetable
		c.update(func() { c.spec = spec })
		c.plan(time.Now())
		c.trimHistory()
		return nil
	})
}

// TriggerNow runs the job immediately, out of band from the schedule but with
// the same concurrency policy. It does not wait for the job to finish.
func (c *CronJob) TriggerNow() error {
	return c.call(func() error { return c.fire(time.Now()) })
}

// Suspend keeps the schedule from starting jobs. Running ones are not affected.
func (c *CronJob) Suspend() error { return c.suspend(true) }

// Resume starts the schedule again.
func (c *CronJob) Resume() error { return c.suspend(false) }

func (c *CronJob) suspend(suspended bool) error {
	return c.call(func() error {
		c.update(func() { c.spec.Suspend = &suspended })
		c.plan(time.Now())
		return nil
	})
}

// Stop ends the schedule and all jobs, and returns when they are over. It fails
// if a process did not end.
func (c *CronJob) Stop() error {
	c.cancel()
	<-c.done
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.left
}

// GetSpec returns the cronjob specification
func (c *CronJob) GetSpec() CronJobSpec {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.spec
}

// GetStatus returns the cronjob status
func (c *CronJob) GetStatus() CronJobStatus {
	c.mu.RLock()
	defer c.mu.RUnlock()
	status := CronJobStatus{
		Active:             make([]*job.Reference, 0, len(c.runs)),
		LastScheduleTime:   c.lastSchedule,
		LastSuccessfulTime: c.lastSuccessful,
	}
	for _, r := range c.runs {
		status.Active = append(status.Active, &job.Reference{Name: r.name})
	}
	return status
}

// GetHistory returns the finished jobs, oldest first.
func (c *CronJob) GetHistory() []*JobHistoryEntry {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return slices.Clone(c.history)
}

// IsScheduled returns whether the cronjob is currently scheduled
func (c *CronJob) IsScheduled() bool { return !c.GetNextSchedule().IsZero() }

// GetNextSchedule returns the next scheduled execution time, or zero.
func (c *CronJob) GetNextSchedule() time.Time {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.next
}

// call runs f in the goroutine and returns its answer.
func (c *CronJob) call(f func() error) error {
	reply := make(chan error, 1)
	select {
	case c.calls <- call{f, reply}:
		return <-reply
	case <-c.ctx.Done():
		return errDeleted
	}
}

func (c *CronJob) update(f func()) {
	c.mu.Lock()
	defer c.mu.Unlock()
	f()
}

func (c *CronJob) loop() {
	defer close(c.done)
	timer := time.NewTimer(0)
	defer timer.Stop()

	for c.ctx.Err() == nil {
		var wake <-chan time.Time
		if !c.next.IsZero() {
			timer.Reset(time.Until(c.next))
			wake = timer.C
		}
		select {
		case <-c.ctx.Done():
		case call := <-c.calls:
			if c.ctx.Err() != nil {
				call.reply <- errDeleted
				continue
			}
			call.reply <- call.f()
		case r := <-c.results:
			c.finish(r)
		case <-wake:
			due, now := c.next, time.Now()
			if now.Before(due) { // the clock was set back a little
				now = due // not the same time once more
			}
			c.plan(now)
			if err := c.fire(due); err != nil {
				slog.Warn("CronJob skipped a run", "cronjob", c.spec.Name, "due", due, "reason", err)
			}
		}
	}

	c.update(func() { c.next = time.Time{} })
	c.waiting = nil
	for len(c.runs) > 0 {
		c.finish(<-c.results)
	}
	for _, entry := range c.history {
		_ = c.jobs.DeleteJob(entry.Name)
	}
}

// plan decides when the schedule fires next after a time.
func (c *CronJob) plan(after time.Time) {
	var next time.Time
	if !*c.spec.Suspend {
		next = c.timetable.after(after)
	}
	c.update(func() { c.next = next })
	if !next.IsZero() {
		c.jobs.Observe(observability.Event{Kind: observability.CronJobNextScheduled, Name: c.spec.Name, UnixTime: float64(next.Unix())})
	}
}

// fire starts a run that was due at a time, as far as the concurrency policy
// allows. An error says why it is skipped.
func (c *CronJob) fire(due time.Time) error {
	now := time.Now()
	c.update(func() { c.lastSchedule = &now })
	c.jobs.Observe(observability.Event{Kind: observability.CronJobScheduled, Name: c.spec.Name, UnixTime: float64(now.Unix())})

	if len(c.runs) > 0 {
		switch ConcurrencyPolicy(c.spec.ConcurrencyPolicy) {
		case ConcurrencyPolicyForbid:
			return fmt.Errorf("job %s is still running", c.runs[0].name)
		case ConcurrencyPolicyReplace:
			c.waiting = &due // finish starts it
			for _, r := range c.runs {
				r.replaced = true
				r.cancel()
			}
			return nil
		}
	}
	return c.start(due)
}

// start starts a job that was due at a time, unless it is too late for it.
func (c *CronJob) start(due time.Time) error {
	now := time.Now()
	if s := c.spec.StartingDeadlineSeconds; s != nil && now.Sub(due) > time.Duration(*s)*time.Second {
		return fmt.Errorf("starting deadline of %ds exceeded", *s)
	}
	ctx, cancel := context.WithCancel(c.ctx)
	r := &run{name: c.newName(now), started: now, cancel: cancel}
	spec := c.spec.CreateJobFromTemplate(r.name)
	c.update(func() { c.runs = append(c.runs, r) })
	go func() {
		status, err := c.jobs.Run(ctx, spec)
		c.results <- result{r, status, err}
	}()
	c.jobs.Observe(observability.Event{Kind: observability.CronJobScheduled, Name: c.spec.Name, Phase: string(job.JobPhaseRunning)})
	slog.Info("Job started", "cronjob", c.spec.Name, "job", r.name)
	return nil
}

// newName names a job by the time, but never like an earlier one.
func (c *CronJob) newName(now time.Time) string {
	c.lastID = max(now.Unix(), c.lastID+1)
	return fmt.Sprintf("%s-%d", c.spec.Name, c.lastID)
}

// finish deals with a job that is over.
func (c *CronJob) finish(r result) {
	r.cancel()
	now := time.Now()
	entry := &JobHistoryEntry{
		Name:           r.name,
		StartTime:      r.started,
		CompletionTime: &now,
		Status:         job.JobPhaseFailed,
		Reason:         "Job failed",
	}
	switch {
	case r.err != nil:
		entry.Reason = r.err.Error()
	case r.status.Phase == job.JobPhaseSucceeded:
		entry.Status = job.JobPhaseSucceeded
		entry.Reason = "Job completed successfully"
	case r.replaced:
		entry.Reason = "Job was replaced by the next one"
	default:
		for _, condition := range r.status.Conditions {
			if condition.Type == job.ConditionFailed {
				entry.Reason = condition.Message
			}
		}
	}
	c.update(func() {
		c.runs = slices.DeleteFunc(slices.Clone(c.runs), func(o *run) bool { return o == r.run })
		if entry.Status == job.JobPhaseSucceeded {
			c.lastSuccessful = &now
		}
	})
	c.record(entry)
	slog.Info("Job completed", "cronjob", c.spec.Name, "job", r.name, "phase", entry.Status)

	if errors.Is(r.err, instance.ErrStillRunning) {
		if c.ctx.Err() != nil {
			c.update(func() { c.left = errors.Join(c.left, r.err) })
		}
		if c.waiting != nil { // two of them would run at once
			c.waiting = nil
			c.record(&JobHistoryEntry{
				Name:           c.newName(now),
				StartTime:      now,
				CompletionTime: &now,
				Status:         job.JobPhaseFailed,
				Reason:         fmt.Sprintf("Not started: job %s did not end", r.name),
			})
		}
	}
	if c.waiting != nil && len(c.runs) == 0 {
		due := *c.waiting
		c.waiting = nil
		if err := c.start(due); err != nil {
			slog.Warn("CronJob skipped a run", "cronjob", c.spec.Name, "due", due, "reason", err)
		}
	}
}

func (c *CronJob) record(entry *JobHistoryEntry) {
	c.jobs.Observe(observability.Event{
		Kind:     observability.CronJobCompleted,
		Name:     c.spec.Name,
		Phase:    string(entry.Status),
		Duration: entry.CompletionTime.Sub(entry.StartTime).Seconds(),
	})
	c.update(func() { c.history = append(c.history, entry) })
	c.trimHistory()
}

// trimHistory keeps the latest entries, as many as the limits allow, and deletes
// the jobs of the others.
func (c *CronJob) trimHistory() {
	succeeded, failed := *c.spec.SuccessfulJobsHistoryLimit, *c.spec.FailedJobsHistoryLimit
	var kept, dropped []*JobHistoryEntry
	for _, entry := range slices.Backward(c.history) {
		limit := &failed
		if entry.Status == job.JobPhaseSucceeded {
			limit = &succeeded
		}
		if *limit <= 0 {
			dropped = append(dropped, entry)
			continue
		}
		*limit--
		kept = append(kept, entry)
	}
	slices.Reverse(kept)
	c.update(func() { c.history = kept })
	for _, entry := range dropped {
		_ = c.jobs.DeleteJob(entry.Name) // it may be gone already, e.g. because of its TTL
	}
}
