package process_group

import (
	"testing"

	mgrpkg "github.com/loykin/provisr/core/internal/manager"
	"github.com/loykin/provisr/core/internal/process"
)

// A group that cannot start must not stop a process that ran before.
func TestGroupFailureKeepsRunningProcess(t *testing.T) {
	mgr := mgrpkg.NewManager()
	t.Cleanup(func() { _ = mgr.Shutdown() })
	if err := mgr.Register(process.Spec{Name: "keep", Command: "sleep 30"}); err != nil {
		t.Fatal(err)
	}
	gs := ServiceGroup{Name: "g", Members: []process.Spec{{Name: "keep", Command: "sleep 30", Instances: 2}}}
	if err := New(mgr).Start(gs); err == nil {
		t.Fatal("expected an error for another number of instances")
	}
	if st, err := mgr.Status("keep"); err != nil || !st.Running {
		t.Fatalf("keep was stopped: %+v, %v", st, err)
	}
}
