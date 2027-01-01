package job

import (
	"context"

	"github.com/loykin/provisr/core/internal/process"
	"github.com/loykin/provisr/core/observability"
)

// ProcessRunner is the process-management capability required by a Job. The
// concrete process manager is an adapter for this port.
type ProcessRunner interface {
	// Run runs a process once, and stops it when the context is canceled. When it
	// returns nothing of the process is left, unless it is
	// instance.ErrStillRunning.
	Run(context.Context, process.Spec) error
	Observe(observability.Event)
}
