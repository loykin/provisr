package job

import (
	"context"
	"testing"
	"time"

	"github.com/loykin/provisr/core/internal/process"
	"github.com/loykin/provisr/core/observability"
)

// slowToEnd runs processes that end only after release is closed.
type slowToEnd struct {
	started  chan struct{}
	stopping chan struct{}
	release  chan struct{}
}

func (s slowToEnd) Observe(observability.Event) {}

func (s slowToEnd) Run(ctx context.Context, _ process.Spec) error {
	s.started <- struct{}{}
	<-ctx.Done()
	s.stopping <- struct{}{}
	<-s.release
	return ctx.Err()
}

// A job that is deleted while it is being updated must not live on in its new
// version.
func TestDeleteDuringUpdate(t *testing.T) {
	for range 50 {
		s := slowToEnd{started: make(chan struct{}, 8), stopping: make(chan struct{}, 8), release: make(chan struct{})}
		jobs := NewManager(s)
		spec := Spec{Name: "work", Command: "x"}
		if _, err := jobs.CreateJob(spec); err != nil {
			t.Fatal(err)
		}
		<-s.started
		updated, deleted := make(chan error, 1), make(chan error, 1)
		go func() { updated <- jobs.UpdateJob("work", spec) }()
		<-s.stopping
		go func() { deleted <- jobs.DeleteJob("work") }()
		time.Sleep(2 * time.Millisecond) // both wait for the process now
		close(s.release)
		<-updated
		if err := <-deleted; err != nil {
			t.Fatal(err)
		}
		if _, exists := jobs.GetJob("work"); exists {
			t.Fatal("the deleted job is still there")
		}
	}
}
