package job

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"sync"
	"time"

	"github.com/loykin/provisr/core/internal/instance"
)

// retryDelay is the time between a failed run and the next one.
const retryDelay = time.Second

// Job runs a command until it has succeeded often enough.
//
// One goroutine starts the runs and counts their results. Whatever ends a job
// early cancels its context, and the job is over only when every run has
// returned. So nothing of a finished job is left running.
type Job struct {
	spec      Spec
	processes ProcessRunner
	cancel    context.CancelCauseFunc
	done      chan struct{}

	mu     sync.RWMutex // the goroutine writes, everybody reads
	status JobStatus
	left   error // processes that did not end although they were killed
}

// cause is why a job was ended early.
type cause struct{ reason, message string }

func (c cause) Error() string { return c.message }

// start runs spec, which must be valid.
func start(spec Spec, processes ProcessRunner) *Job {
	spec.GetDefaults()
	ctx, cancel := context.WithCancelCause(context.Background())
	now := time.Now()
	j := &Job{
		spec:      spec,
		processes: processes,
		cancel:    cancel,
		done:      make(chan struct{}),
		status:    JobStatus{Phase: JobPhaseRunning, StartTime: &now},
	}
	j.addCondition(ConditionComplete, "False", "JobStarted", "Job has started execution")
	go j.run(ctx)
	return j
}

// Stop ends the job and returns when all of its processes have ended. It fails
// if one of them did not.
func (j *Job) Stop() error {
	j.cancel(cause{"JobStopped", "Job was manually stopped"})
	<-j.done
	j.mu.RLock()
	defer j.mu.RUnlock()
	return j.left
}

// Done returns a channel that is closed when the job is over.
func (j *Job) Done() <-chan struct{} { return j.done }

// GetStatus returns the current job status.
func (j *Job) GetStatus() JobStatus {
	j.mu.RLock()
	defer j.mu.RUnlock()
	status := j.status
	status.Conditions = slices.Clone(status.Conditions)
	return status
}

// GetSpec returns the job specification.
func (j *Job) GetSpec() Spec { return j.spec }

func (j *Job) run(ctx context.Context) {
	defer close(j.done)
	defer j.cancel(nil)
	if s := j.spec.ActiveDeadlineSeconds; s != nil {
		deadline := time.Duration(*s) * time.Second
		limited, release := context.WithTimeoutCause(ctx, deadline, cause{
			"DeadlineExceeded", fmt.Sprintf("Job was active longer than specified deadline %s", deadline),
		})
		defer release()
		ctx = limited
	}
	slog.Info("Job started", "name", j.spec.Name)

	type result struct {
		number int32
		err    error
	}
	var (
		results = make(chan result)
		active  int32            // runs that have not returned
		numbers numbers          // tells them apart
		retry   <-chan time.Time // set while waiting after a failure
		ended   = ctx.Done()
	)
	for {
		for ctx.Err() == nil && retry == nil && active < min(*j.spec.Parallelism, *j.spec.Completions-j.status.Succeeded) {
			n := numbers.take()
			active++
			go func() { results <- result{n, j.runOnce(ctx, n)} }()
		}
		j.update(func() { j.status.Active = active })
		if active == 0 && (ctx.Err() != nil || j.status.Succeeded >= *j.spec.Completions) {
			break
		}

		select {
		case r := <-results:
			active--
			switch {
			case r.err == nil:
				j.update(func() { j.status.Succeeded++ })
			case ctx.Err() != nil: // stopped, which says nothing about the command
				if errors.Is(r.err, instance.ErrStillRunning) {
					j.update(func() { j.left = errors.Join(j.left, r.err) })
				}
			default:
				slog.Warn("Job process failed", "job", j.spec.Name, "number", r.number, "error", r.err)
				j.update(func() { j.status.Failed++ })
				if j.spec.CompletionMode == string(CompletionModeIndexed) {
					numbers.again(r.number)
				}
				retry = time.After(retryDelay)
				if limit := *j.spec.BackoffLimit; j.status.Failed > limit {
					j.cancel(cause{"BackoffLimitExceeded", fmt.Sprintf("Job has reached the specified backoff limit %d: %v", limit, r.err)})
				}
			}
		case <-retry:
			retry = nil
		case <-ended:
			ended = nil // wait for the results only
		}
	}
	j.finish(context.Cause(ctx))
}

// runOnce runs the command as process number n.
func (j *Job) runOnce(ctx context.Context, n int32) error {
	spec := j.spec.ToProcessSpec()
	spec.Name = fmt.Sprintf("%s-%d", j.spec.Name, n)
	spec.Env = append(spec.Env,
		fmt.Sprintf("JOB_NAME=%s", j.spec.Name),
		fmt.Sprintf("JOB_COMPLETION_INDEX=%d", n),
	)
	return j.processes.Run(ctx, *spec)
}

// numbers hands out 0, 1, 2 and so on, and first those that are needed again.
type numbers struct {
	next   int32
	failed []int32
}

func (n *numbers) again(number int32) { n.failed = append(n.failed, number) }

func (n *numbers) take() int32 {
	if len(n.failed) > 0 {
		number := n.failed[0]
		n.failed = n.failed[1:]
		return number
	}
	n.next++
	return n.next - 1
}

func (j *Job) update(f func()) {
	j.mu.Lock()
	defer j.mu.Unlock()
	f()
}

// finish records the outcome. A job that has all of its completions succeeded,
// even if it was ended at the same moment.
func (j *Job) finish(err error) {
	j.update(func() {
		now := time.Now()
		j.status.CompletionTime = &now
		if j.status.Succeeded >= *j.spec.Completions {
			j.status.Phase = JobPhaseSucceeded
			j.addCondition(ConditionComplete, "True", "JobCompleted", "Job completed successfully")
			return
		}
		var c cause
		errors.As(err, &c)
		if j.left != nil {
			c.message += ": " + j.left.Error()
		}
		j.status.Phase = JobPhaseFailed
		j.addCondition(ConditionFailed, "True", c.reason, c.message)
	})
	slog.Info("Job ended", "name", j.spec.Name, "phase", j.status.Phase, "cause", err)
}

// addCondition sets the condition of a type.
func (j *Job) addCondition(conditionType ConditionType, status, reason, message string) {
	now := time.Now()
	j.status.Conditions = slices.DeleteFunc(slices.Clone(j.status.Conditions), func(c Condition) bool {
		return c.Type == conditionType
	})
	j.status.Conditions = append(j.status.Conditions, Condition{
		Type:               conditionType,
		Status:             status,
		LastProbeTime:      &now,
		LastTransitionTime: &now,
		Reason:             reason,
		Message:            message,
	})
}
