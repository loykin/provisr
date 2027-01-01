package manager

import (
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/loykin/provisr/core/internal/process"
	"github.com/loykin/provisr/core/internal/testproc"
)

// stoppedSets registers sets without starting them.
func stoppedSets(t *testing.T, specs ...process.Spec) *Manager {
	t.Helper()
	m := NewManager()
	t.Cleanup(func() { _ = m.Shutdown() })
	for _, spec := range specs {
		spec.Command = "true"
		if err := m.Recover(spec); err != nil {
			t.Fatal(err)
		}
	}
	return m
}

func found(m *Manager, pattern string) string {
	var names []string
	for _, p := range m.registry.find(pattern) {
		names = append(names, p.name)
	}
	return strings.Join(names, " ")
}

func TestRegistry_FindIsExact(t *testing.T) {
	m := stoppedSets(t, process.Spec{Name: "web", Instances: 2}, process.Spec{Name: "web-canary"}, process.Spec{Name: "db"})
	for pattern, want := range map[string]string{
		"web":        "web-1 web-2",
		"web-1":      "web-1",
		"web-canary": "web-canary",
		"web-*":      "web-1 web-2 web-canary",
		"we":         "",
		"":           "db web-1 web-2 web-canary",
	} {
		if got := found(m, pattern); got != want {
			t.Errorf("%q found %q, want %q", pattern, got, want)
		}
	}
}

func TestRegistry_NameMeansOneThing(t *testing.T) {
	m := stoppedSets(t, process.Spec{Name: "web", Instances: 2}, process.Spec{Name: "api-1"})
	for _, spec := range []process.Spec{
		{Name: "web"},
		{Name: "web-1"},
		{Name: "web-1", Instances: 2},
		{Name: "api", Instances: 2},
	} {
		spec.Command = "true"
		if err := m.RegisterN(spec); err == nil {
			t.Errorf("%s x%d was registered", spec.Name, spec.Instances)
		}
	}
	if got := found(m, ""); got != "api-1 web-1 web-2" {
		t.Errorf("registered: %q", got)
	}
}

func TestRegistry_GetSpecIsWhatWasRegistered(t *testing.T) {
	m := stoppedSets(t, process.Spec{Name: "web", Instances: 2, PIDFile: "web.pid"})
	for _, name := range []string{"web", "web-2"} {
		spec, err := m.GetSpec(name)
		if err != nil || spec.Name != name || spec.Instances != 2 || spec.PIDFile != "web.pid" {
			t.Errorf("GetSpec(%s) = %+v, %v", name, spec, err)
		}
	}
}

func TestManager_RegisterStartsAllInstancesAgain(t *testing.T) {
	t.Parallel()
	m := NewManager()
	t.Cleanup(func() { _ = m.Shutdown() })
	spec := specFor("web", testproc.New(t, testproc.Beat))
	spec.Instances = 2
	for range 2 {
		mustRegister(t, m, spec)
		if n, _ := m.Count("web"); n != 2 {
			t.Fatalf("%d instances run", n)
		}
		if err := m.StopAll("web", time.Second); err != nil {
			t.Fatal(err)
		}
	}
	if base, err := m.UnregisterInstances("web", time.Second); err != nil || base != "web" {
		t.Fatal(base, err)
	}
	if got := found(m, ""); got != "" {
		t.Errorf("left: %q", got)
	}
}

func TestManager_GroupStopKeepsOthers(t *testing.T) {
	t.Parallel()
	m := NewManager()
	t.Cleanup(func() { _ = m.Shutdown() })
	web := specFor("web", testproc.New(t, testproc.Beat))
	web.Instances = 2
	mustRegister(t, m, web)
	mustRegister(t, m, specFor("web-canary", testproc.New(t, testproc.Beat)))
	m.SetInstanceGroups([]InstanceGroup{{Name: "g", Members: []process.Spec{web}}})
	if err := m.InstanceGroupStop("g", time.Second); err != nil {
		t.Fatal(err)
	}
	if n, _ := m.Count(""); n != 1 {
		t.Errorf("%d processes run, want only web-canary", n)
	}
}

func TestManager_FailedUpdateRestoresSet(t *testing.T) {
	t.Parallel()
	m := NewManager()
	t.Cleanup(func() { _ = m.Shutdown() })
	old := specFor("web", testproc.New(t, testproc.Beat))
	old.Instances = 2
	mustRegister(t, m, old)
	if err := m.Stop("web-2", time.Second); err != nil {
		t.Fatal(err)
	}
	broken := old
	broken.Instances, broken.WorkDir = 3, filepath.Join(t.TempDir(), "missing")
	if _, err := m.UpdateInstances("web-1", broken, time.Second); err == nil {
		t.Fatal("no error")
	}
	if got := found(m, ""); got != "web-1 web-2" {
		t.Errorf("registered: %q", got)
	}
	one, _ := m.Status("web-1")
	two, _ := m.Status("web-2")
	if one.State != "running" || two.State != "stopped" {
		t.Errorf("web-1 is %s, web-2 is %s", one.State, two.State)
	}
	if spec, _ := m.GetSpec("web"); spec.Instances != 2 || spec.WorkDir != "" {
		t.Errorf("spec = %+v", spec)
	}
}

// A process must not come back because it was unregistered during an update.
func TestManager_UpdateAndUnregisterExclude(t *testing.T) {
	t.Parallel()
	m := NewManager()
	t.Cleanup(func() { _ = m.Shutdown() })
	p := testproc.New(t, testproc.Stubborn)
	spec := specFor("web", p)
	mustRegister(t, m, spec)
	p.WaitMarks(t, 1)
	updated := make(chan error, 1)
	go func() { _, err := m.UpdateInstances("web", spec, time.Second); updated <- err }()
	web, err := m.registry.process("web")
	if err != nil || !waitUntilState(t, web.Supervisor, "stopping", 5*time.Second) {
		t.Fatal("never stopping", err)
	}
	if err := m.Unregister("web", time.Second); err == nil {
		t.Error("unregistered during an update")
	}
	if _, err := m.UpdateInstances("web", spec, time.Second); err == nil {
		t.Error("two updates at once")
	}
	if err := <-updated; err != nil {
		t.Fatal(err)
	}
	if err := m.Unregister("web", 0); err != nil {
		t.Error(err)
	}
}

func TestManager_ApplyConfigGoesOnAfterFailure(t *testing.T) {
	t.Parallel()
	m := NewManager()
	t.Cleanup(func() { _ = m.Shutdown() })
	bad := specFor("a", testproc.New(t, testproc.Beat))
	bad.WorkDir = filepath.Join(t.TempDir(), "missing")
	unknown := specFor("b", testproc.New(t, testproc.Beat))
	unknown.PIDFile = t.TempDir() // cannot be read
	dependent := specFor("c", testproc.New(t, testproc.Beat))
	dependent.DependsOn = []string{"b"}
	err := m.ApplyConfig([]process.Spec{bad, unknown, dependent, specFor("d", testproc.New(t, testproc.Beat))})
	if err == nil {
		t.Fatal("no error")
	}
	for name, want := range map[string]bool{"a": false, "b": false, "c": false, "d": true} {
		if st, err := m.Status(name); err != nil || st.Running != want {
			t.Errorf("%s: running = %v, %v", name, st.Running, err)
		}
	}
}

func TestManager_ApplyConfigRejectsDuplicates(t *testing.T) {
	m := NewManager()
	for _, name := range []string{"web", "web-1"} {
		err := m.ApplyConfig([]process.Spec{{Name: "web", Command: "true", Instances: 2}, {Name: name, Command: "true"}})
		if err == nil || found(m, "") != "" {
			t.Errorf("%s: %v, registered %q", name, err, found(m, ""))
		}
	}
}

// Restarting the daemon finds every instance again. What runs is left alone;
// the next start uses the configuration of today.
func TestManager_RecoversInstancesAndAppliesNewSpec(t *testing.T) {
	t.Parallel()
	spec := specFor("web", testproc.New(t, testproc.Beat))
	spec.Instances, spec.Detached = 2, true
	spec.PIDFile = filepath.Join(t.TempDir(), "web.pid")
	first := NewManager()
	mustRegister(t, first, spec)
	before, _ := first.StatusAll("web")
	if err := first.Shutdown(); err != nil {
		t.Fatal(err)
	}

	changed := testproc.New(t, testproc.Beat)
	spec.Env = specFor("web", changed).Env
	next := NewManager()
	t.Cleanup(func() { _ = next.UnregisterAll("", 0) })
	if err := next.ApplyConfig([]process.Spec{spec}); err != nil {
		t.Fatal(err)
	}
	after, _ := next.StatusAll("web")
	for i := range before {
		if len(after) != 2 || after[i].PID != before[i].PID {
			t.Fatalf("before %+v, after %+v", before, after)
		}
	}
	if changed.Marks() != 0 {
		t.Error("a running process was replaced")
	}
	if err := next.Stop("web-1", time.Second); err != nil {
		t.Fatal(err)
	}
	if err := next.Start("web-1"); err != nil {
		t.Fatal(err)
	}
	changed.WaitMarks(t, 1)
}

// An embedding program may know only the name and the PID file.
func TestManager_RecoverWithoutCommandUsesPIDFile(t *testing.T) {
	t.Parallel()
	p := testproc.New(t, testproc.Beat)
	spec := specFor("a", p)
	spec.Detached, spec.PIDFile = true, filepath.Join(t.TempDir(), "a.pid")
	first := NewManager()
	mustRegister(t, first, spec)
	if err := first.Shutdown(); err != nil {
		t.Fatal(err)
	}
	next := NewManager()
	t.Cleanup(func() { _ = next.UnregisterAll("", 0) })
	if err := next.Recover(process.Spec{Name: "a", PIDFile: spec.PIDFile}); err != nil {
		t.Fatal(err)
	}
	if got, _ := next.GetSpec("a"); got.Command != spec.Command || !got.Detached {
		t.Errorf("GetSpec = %+v", got)
	}
	if err := next.Stop("a", time.Second); err != nil {
		t.Fatal(err)
	}
	if err := next.Start("a"); err != nil {
		t.Errorf("Start after recovery: %v", err)
	}
}
