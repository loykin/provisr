package manager

import (
	"context"
	"log/slog"
	"sync"
	"time"

	"github.com/loykin/provisr/core/history"
)

const (
	historyQueue   = 1024             // events a store may be behind
	historyTimeout = 10 * time.Second // for one event
	historyFlush   = 5 * time.Second  // for the rest, when provisr ends
)

// recorder passes history events on to the sinks. Each sink has a queue and a
// goroutine of its own, so that one that is slow or hangs delays neither the
// processes nor the other sinks. What does not fit into its queue is lost.
type recorder struct {
	mu      sync.Mutex
	outlets []*outlet
}

type outlet struct {
	sink   history.Sink
	queue  chan history.Event
	ctx    context.Context
	cancel context.CancelFunc
	done   chan struct{}
	full   bool // events are being lost; protected by recorder.mu
}

// set replaces the sinks. The previous ones still get what was recorded.
func (r *recorder) set(sinks ...history.Sink) {
	outlets := make([]*outlet, 0, len(sinks))
	for _, sink := range sinks {
		o := &outlet{sink: sink, queue: make(chan history.Event, historyQueue), done: make(chan struct{})}
		o.ctx, o.cancel = context.WithCancel(context.Background())
		go o.run()
		outlets = append(outlets, o)
	}
	for _, o := range r.swap(outlets) {
		close(o.queue)
	}
}

// close returns once the sinks have got everything, or after wait.
func (r *recorder) close(wait time.Duration) {
	outlets := r.swap(nil)
	for _, o := range outlets {
		close(o.queue)
	}
	limit := time.NewTimer(wait)
	defer limit.Stop()
	for _, o := range outlets {
		select {
		case <-o.done:
			continue
		case <-limit.C:
		}
		slog.Warn("A history store did not take all events in time")
		for _, late := range outlets {
			late.cancel()
		}
		return
	}
}

func (r *recorder) swap(outlets []*outlet) []*outlet {
	r.mu.Lock()
	defer r.mu.Unlock()
	old := r.outlets
	r.outlets = outlets
	return old
}

// wanted reports whether anybody listens.
func (r *recorder) wanted() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.outlets) > 0
}

// record never waits.
func (r *recorder) record(e history.Event) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, o := range r.outlets {
		select {
		case o.queue <- e:
			o.full = false
		default:
			if !o.full {
				slog.Warn("A history store is too slow, events are lost", "process", e.Record.Name)
			}
			o.full = true
		}
	}
}

func (o *outlet) run() {
	defer close(o.done)
	defer o.cancel()
	for e := range o.queue {
		if o.ctx.Err() != nil {
			return
		}
		ctx, cancel := context.WithTimeout(o.ctx, historyTimeout)
		err := o.sink.Send(ctx, e)
		cancel()
		if err != nil {
			slog.Warn("Failed to record history", "process", e.Record.Name, "event", e.Type, "error", err)
		}
	}
}
