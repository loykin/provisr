package manager

import (
	"testing"
	"time"

	"github.com/loykin/provisr/core/internal/process"
	"github.com/loykin/provisr/core/internal/testproc"
)

// The tests in this file state what callers may rely on, identically on every
// OS. They use only the public behavior of Manager.

func specFor(name string, p testproc.Program) process.Spec {
	return process.Spec{Name: name, Args: p.Args(), Env: p.Env()}
}

func mustRegister(t *testing.T, m *Manager, spec process.Spec) {
	t.Helper()
	if err := m.Register(spec); err != nil {
		t.Fatalf("Register: %v", err)
	}
	t.Cleanup(func() { _ = m.Stop(spec.Name, time.Second) })
}

func TestContract_QuotedExecutablePathRuns(t *testing.T) {
	t.Parallel()
	p := testproc.New(t, testproc.Once)
	m := NewManager()
	// The redirection needs a shell on every OS.
	mustRegister(t, m, process.Spec{Name: "quoted", Command: p.Shell() + " 2>&1", Env: p.Env()})
	p.WaitMarks(t, 1)
}

func TestContract_QuotedHookCommandRuns(t *testing.T) {
	t.Parallel()
	p, hook := testproc.New(t, testproc.Once), testproc.New(t, testproc.Once)
	m := NewManager()
	spec := specFor("hooked", p)
	spec.Lifecycle.PreStart = []process.Hook{{Name: "quoted", Command: hook.Shell(), Env: hook.Env()}}
	mustRegister(t, m, spec)
	hook.WaitMarks(t, 1)
}
