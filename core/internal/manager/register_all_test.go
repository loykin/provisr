package manager

import (
	"strings"
	"testing"
	"time"

	"github.com/loykin/provisr/core/internal/process"
	"github.com/loykin/provisr/core/internal/testproc"
)

// running names the processes that run or are going to be started again.
func running(m *Manager) string {
	var names []string
	for _, p := range m.registry.find("") {
		if p.wanted() {
			names = append(names, p.name)
		}
	}
	return strings.Join(names, " ")
}

// A RegisterAll that fails leaves everything running that ran before.
func TestManager_RegisterAllUndoesOnlyItsOwnStarts(t *testing.T) {
	t.Parallel()
	beat := func(t *testing.T, name string, instances int) process.Spec {
		spec := specFor(name, testproc.New(t, testproc.Beat))
		spec.Instances = instances
		return spec
	}
	bad := func(t *testing.T) process.Spec {
		spec := specFor("bad", testproc.New(t, testproc.Fail))
		spec.StartDuration = 10 * time.Second
		return spec
	}
	for name, specs := range map[string]func(*testing.T) []process.Spec{
		"another number of instances": func(t *testing.T) []process.Spec {
			return []process.Spec{beat(t, "new", 1), beat(t, "keep", 3)}
		},
		"a later member fails": func(t *testing.T) []process.Spec {
			return []process.Spec{beat(t, "keep", 2), beat(t, "new", 2), bad(t)}
		},
		"the failed one is retried": func(t *testing.T) []process.Spec {
			spec := bad(t)
			spec.AutoRestart, spec.RestartInterval = true, time.Hour
			return []process.Spec{spec}
		},
		"a dependency was started": func(t *testing.T) []process.Spec {
			spec := beat(t, "new", 1)
			spec.DependsOn = []string{"idle", "keep-1"}
			return []process.Spec{spec, bad(t)}
		},
		"only the second instance fails": func(t *testing.T) []process.Spec {
			spec := beat(t, "new", 2)
			// The directory can be made only once.
			spec.Lifecycle.PreStart = []process.Hook{{Name: "once", Command: "mkdir once", WorkDir: t.TempDir()}}
			return []process.Spec{spec}
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			m := NewManager()
			t.Cleanup(func() { _ = m.Shutdown() })
			mustRegister(t, m, beat(t, "keep", 2))
			mustRegister(t, m, beat(t, "idle", 1))
			for _, stopped := range []string{"keep-2", "idle"} {
				if err := m.Stop(stopped, time.Second); err != nil {
					t.Fatal(err)
				}
			}
			before, err := m.Status("keep-1")
			if err != nil {
				t.Fatal(err)
			}

			if err := m.RegisterAll(specs(t)); err == nil {
				t.Fatal("no error")
			}
			if got := running(m); got != "keep-1" {
				t.Errorf("running: %q", got)
			}
			if after, err := m.Status("keep-1"); err != nil || !after.Running || after.PID != before.PID {
				t.Errorf("keep-1 was touched: %+v, %v", after, err)
			}
		})
	}
}
