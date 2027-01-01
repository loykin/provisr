package instance

import "time"

// osProcess is everything that differs between operating systems once a
// process runs. Implementations hold no state about whether it has ended.
type osProcess interface {
	// wait blocks until the process itself has ended.
	wait() Exit
	// terminate asks the process and its group to end. Success does not mean
	// that the request was delivered.
	terminate() error
	// kill ends the process and its group by force.
	kill() error
	// groupEmpty reports whether nobody is left. It is called only after wait
	// has returned, and reports false when it cannot tell.
	groupEmpty() bool
	// release frees what the OS holds for this process.
	release()
}

// processInfo identifies a process. Every OS provides inspect to read it,
// which fails with ErrNotRunning when there is no such process.
type processInfo struct {
	id        uint64 // start time in the units of the OS; never changes
	startedAt time.Time
	ended     bool // it has ended and waits for its parent to collect it
}

// startedIn compares with a recorded second. Linux derives the start from the
// boot time, which may move by one.
func (p processInfo) startedIn(unix int64) bool {
	diff := p.startedAt.Unix() - unix
	return -1 <= diff && diff <= 1
}
