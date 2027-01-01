package cronjob

import (
	"context"

	"github.com/loykin/provisr/core/internal/job"
	"github.com/loykin/provisr/core/observability"
)

// JobRunner is the job-management capability required by scheduling.
type JobRunner interface {
	// Run creates a job and returns once it is over. It stops the job when the
	// context is canceled. An error means that the job was not created, or that
	// one of its processes did not end (instance.ErrStillRunning).
	Run(context.Context, job.Spec) (job.JobStatus, error)
	// DeleteJob forgets a job that is over.
	DeleteJob(name string) error
	Observe(observability.Event)
}
