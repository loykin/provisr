package instance

import (
	"bytes"
	"errors"
	"os"
	"os/exec"
	"testing"
	"time"

	"github.com/loykin/provisr/core/internal/testproc"
)

// The tests in this file run real processes and hold on every OS.

func start(t *testing.T, p testproc.Program, o Options) *Instance {
	t.Helper()
	cmd := exec.Command(p.Args()[0])
	cmd.Env = append(os.Environ(), p.Env()...)
	i, err := Launch(cmd, o)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = i.Stop(0) })
	return i
}

func waitDone(t *testing.T, i *Instance) Exit {
	t.Helper()
	select {
	case <-i.Done():
	case <-time.After(15 * time.Second):
		t.Fatal("instance did not end")
	}
	return i.Exit()
}

func TestLaunch_ExitCodeAndOutput(t *testing.T) {
	t.Parallel()
	p := testproc.New(t, testproc.Print)
	for range 20 {
		var stdout, stderr bytes.Buffer
		exit := waitDone(t, start(t, p, Options{Stdout: &stdout, Stderr: &stderr}))
		if !exit.Known || exit.Code != 3 || exit.Err == nil || exit.At.IsZero() {
			t.Fatalf("Exit = %+v, want known code 3", exit)
		}
		if stdout.String() != "out" || stderr.String() != "err" {
			t.Fatalf("output = %q, %q", stdout.String(), stderr.String())
		}
	}
}

func TestLaunch_MissingProgram(t *testing.T) {
	t.Parallel()
	if i, err := Launch(exec.Command("provisr-no-such-program"), Options{Stdout: &bytes.Buffer{}}); err == nil {
		_ = i.Stop(0)
		t.Fatal("no error")
	}
}

func TestStop_EndsChildren(t *testing.T) {
	t.Parallel()
	for _, detached := range []bool{false, true} {
		p := testproc.New(t, testproc.Parent)
		i := start(t, p, Options{Detached: detached})
		p.WaitMarks(t, 2)
		if err := i.Stop(time.Second); err != nil {
			t.Fatalf("detached=%v: %v", detached, err)
		}
		if p.Beating() {
			t.Fatalf("detached=%v: child survived", detached)
		}
	}
}

func TestStop_LeavesTimeToCleanUp(t *testing.T) {
	t.Parallel()
	p := testproc.New(t, testproc.Graceful)
	i := start(t, p, Options{})
	p.WaitMarks(t, 1)
	if err := i.Stop(10 * time.Second); err != nil {
		t.Fatal(err)
	}
	if exit := i.Exit(); p.Marks() != 2 || exit.Code != 0 || exit.Err != nil {
		t.Fatalf("marks = %d, Exit = %+v; want a clean end", p.Marks(), exit)
	}
}

func TestStop_KillsWhatIgnoresTheRequest(t *testing.T) {
	t.Parallel()
	p := testproc.New(t, testproc.Stubborn)
	i := start(t, p, Options{})
	p.WaitMarks(t, 2)
	began := time.Now()
	if err := i.Stop(time.Second); err != nil {
		t.Fatal(err)
	}
	if took := time.Since(began); took < time.Second {
		t.Fatalf("killed after %v, before its grace was over", took)
	}
	if p.Beating() {
		t.Fatal("process survived")
	}
}

func TestExit_DoesNotWaitForChildHoldingOutput(t *testing.T) {
	t.Parallel()
	for _, mode := range []testproc.Mode{testproc.OrphanFail, testproc.OrphanStubborn} {
		p := testproc.New(t, mode)
		var out bytes.Buffer
		i := start(t, p, Options{Stdout: &out, Stderr: &out})
		if exit := waitDone(t, i); !exit.Known || exit.Code != 7 {
			t.Fatalf("%s: Exit = %+v, want code 7", mode, exit)
		}
		if p.Marks() == 0 || p.Beating() {
			t.Fatalf("%s: child never ran or survived", mode)
		}
	}
}

func TestAdopt(t *testing.T) {
	t.Parallel()
	p := testproc.New(t, testproc.Beat)
	original := start(t, p, Options{})
	p.WaitMarks(t, 1)
	started := original.StartedAt().Unix()

	if _, err := Adopt(original.PID(), started-60); !errors.Is(err, ErrNotRunning) {
		t.Fatalf("other process with the same PID: %v", err)
	}
	i, err := Adopt(original.PID(), started)
	if err != nil {
		t.Fatal(err)
	}
	if err := i.Stop(time.Second); err != nil {
		t.Fatal(err)
	}
	if exit := i.Exit(); exit.Known || exit.At.IsZero() {
		t.Fatalf("Exit = %+v, want an unknown result", exit)
	}
	waitDone(t, original)
	if p.Beating() {
		t.Fatal("process survived")
	}
	if _, err := Adopt(original.PID(), started); !errors.Is(err, ErrNotRunning) {
		t.Fatalf("ended process: %v", err)
	}
}

func TestAdopt_NoticesEnd(t *testing.T) {
	t.Parallel()
	original := start(t, testproc.New(t, testproc.Sleep), Options{})
	i, err := Adopt(original.PID(), original.StartedAt().Unix())
	if err != nil {
		t.Fatal(err)
	}
	waitDone(t, i)
}
