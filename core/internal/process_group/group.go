package process_group

import (
	"fmt"
	"time"

	"github.com/loykin/provisr/core/internal/manager"
	"github.com/loykin/provisr/core/internal/process"
)

// ServiceGroup defines a group of different services to be managed together.
// Each member is a full process.Spec; Instances is honored per member.
// Name is a logical group identifier used for diagnostics only.
type ServiceGroup struct {
	Name    string
	Members []process.Spec
}

// Group provides start/stop/status operations over a set of processes
// using an underlying process.Manager.

type Group struct {
	mgr *manager.Manager
}

func New(mgr *manager.Manager) *Group { return &Group{mgr: mgr} }

// Start starts all members. If one fails, what this call started is stopped
// again. Processes that ran before keep running.
func (g *Group) Start(gs ServiceGroup) error {
	if err := g.mgr.RegisterAll(gs.Members); err != nil {
		return fmt.Errorf("group %s start failed on %w", gs.Name, err)
	}
	return nil
}

// Stop stops all members regardless of their state, best-effort.
// Returns the first error encountered.
func (g *Group) Stop(gs ServiceGroup, wait time.Duration) error {
	var firstErr error
	for _, m := range gs.Members {
		if err := g.mgr.StopAll(m.Name, wait); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}

// Status returns a map of member base name to its instance statuses.
func (g *Group) Status(gs ServiceGroup) (map[string][]process.Status, error) {
	res := make(map[string][]process.Status, len(gs.Members))
	for _, m := range gs.Members {
		sts, err := g.mgr.StatusAll(m.Name)
		if err != nil {
			return nil, err
		}
		res[m.Name] = sts
	}
	return res, nil
}
