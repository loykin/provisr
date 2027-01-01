package instance

import (
	"io"
	"os"
	"os/exec"
	"sync"
	"time"
)

// outputWait is how long output may still arrive after everybody has ended.
// It runs out only when a child that left the group keeps the output open.
const outputWait = time.Second

// output copies what a process prints. It owns the pipes, so that waiting for
// the process does not depend on who else holds them.
type output struct {
	child   []*os.File // ends given to the process
	streams []*stream
	copying sync.WaitGroup
}

type stream struct {
	r  *os.File
	mu sync.Mutex
	w  io.Writer // nil once closed
}

func (s *stream) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.w != nil {
		// A failing log must not block the process, so keep reading.
		_, _ = s.w.Write(p)
	}
	return len(p), nil
}

func connectOutput(cmd *exec.Cmd, stdout, stderr io.Writer) (*output, error) {
	o := &output{}
	for _, c := range []struct {
		w   io.Writer
		dst *io.Writer
	}{{stdout, &cmd.Stdout}, {stderr, &cmd.Stderr}} {
		if c.w == nil {
			continue
		}
		r, child, err := os.Pipe()
		if err != nil {
			o.started()
			o.close(0)
			return nil, err
		}
		s := &stream{r: r, w: c.w}
		o.child = append(o.child, child)
		o.streams = append(o.streams, s)
		o.copying.Go(func() { _, _ = io.Copy(s, r) })
		*c.dst = child
	}
	return o, nil
}

// started closes the ends that now belong to the process.
func (o *output) started() {
	for _, f := range o.child {
		_ = f.Close()
	}
	o.child = nil
}

// close delivers what is left, waiting at most for the given time. No writer
// is used after it returns.
func (o *output) close(wait time.Duration) {
	copied := make(chan struct{})
	go func() {
		o.copying.Wait()
		close(copied)
	}()
	limit := time.NewTimer(wait)
	defer limit.Stop()
	select {
	case <-copied:
	case <-limit.C:
	}
	for _, s := range o.streams {
		s.mu.Lock()
		s.w = nil
		s.mu.Unlock()
		_ = s.r.Close()
	}
}
