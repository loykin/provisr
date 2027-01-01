package instance

import (
	"errors"
	"slices"
	"testing"
	"testing/synctest"
	"time"
)

// fakeProcess lets the steps of ending be checked without an OS, in the
// virtual time of synctest. It is used only from inside one bubble.
type fakeProcess struct {
	ended    chan struct{}
	children bool // somebody else is in the group

	onTerminate, onKill func(*fakeProcess)

	started time.Time
	calls   []string
}

func (p *fakeProcess) wait() Exit {
	<-p.ended
	return Exit{Known: true, Code: 7, At: time.Now()}
}

func (p *fakeProcess) called(name string, react func(*fakeProcess)) error {
	p.calls = append(p.calls, name+"@"+time.Since(p.started).Round(time.Second).String())
	if react != nil {
		react(p)
	}
	return nil
}

func (p *fakeProcess) terminate() error { return p.called("terminate", p.onTerminate) }
func (p *fakeProcess) kill() error      { return p.called("kill", p.onKill) }
func (p *fakeProcess) groupEmpty() bool { return !p.children }
func (p *fakeProcess) release()         { _ = p.called("release", nil) }

func exitAll(p *fakeProcess) { p.children = false; close(p.ended) }

func (p *fakeProcess) start() *Instance {
	p.ended, p.started = make(chan struct{}), time.Now()
	return newInstance(1, p.started, p, &output{})
}

func (p *fakeProcess) expect(t *testing.T, calls ...string) {
	t.Helper()
	synctest.Wait()
	if !slices.Equal(p.calls, calls) {
		t.Fatalf("calls = %v, want %v", p.calls, calls)
	}
}

func TestProcedure_EmptyGroupIsNotSignaled(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		p := &fakeProcess{}
		i := p.start()
		close(p.ended)
		if got := i.Exit(); got.Code != 7 || !got.Known {
			t.Fatalf("Exit = %+v", got)
		}
		p.expect(t, "release@0s")
	})
}

func TestProcedure_KillOnlyAfterGrace(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		p := &fakeProcess{children: true, onKill: exitAll}
		if err := p.start().Stop(3 * time.Second); err != nil {
			t.Fatal(err)
		}
		p.expect(t, "terminate@0s", "kill@3s", "release@3s")
	})
}

func TestProcedure_ChildrenOutliveProcess(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		p := &fakeProcess{children: true, onKill: func(p *fakeProcess) { p.children = false }}
		i := p.start()
		close(p.ended)
		<-i.Done()
		p.expect(t, "terminate@0s", "kill@5s", "release@5s")
	})
}

func TestProcedure_ChildrenThatCannotBeKilled(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		p := &fakeProcess{children: true}
		i := p.start()
		close(p.ended)
		<-i.Done()
		p.expect(t, "terminate@0s", "kill@5s", "release@7s")
	})
}

func TestProcedure_EarliestDeadlineCounts(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		p := &fakeProcess{onKill: exitAll}
		i := p.start()
		first := make(chan error)
		go func() { first <- i.Stop(time.Minute) }()
		time.Sleep(time.Second)
		if err := i.Stop(2 * time.Second); err != nil {
			t.Fatal(err)
		}
		if err := <-first; err != nil {
			t.Fatal(err)
		}
		if err := i.Stop(0); err != nil {
			t.Fatalf("Stop after the end: %v", err)
		}
		p.expect(t, "terminate@0s", "kill@3s", "release@3s")
	})
}

func TestProcedure_ProcessThatCannotBeKilledIsNotEnded(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		p := &fakeProcess{}
		i := p.start()
		if err := i.Stop(0); !errors.Is(err, ErrStillRunning) {
			t.Fatalf("Stop = %v, want ErrStillRunning", err)
		}
		select {
		case <-i.Done():
			t.Fatal("reported as ended while it runs")
		default:
		}
		synctest.Wait() // the instance is done with the fake for now
		p.onKill = exitAll
		if err := i.Stop(0); err != nil {
			t.Fatalf("second Stop: %v", err)
		}
	})
}
