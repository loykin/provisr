package server

import (
	"math"
	"net/http"
	"os"
	"path/filepath"
	"testing"

	"github.com/loykin/provisr/core"
)

func TestProgramFileStaysInProgramsDirectory(t *testing.T) {
	root := t.TempDir()
	programsDir := filepath.Join(root, "programs")
	if err := os.MkdirAll(filepath.Join(programsDir, "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	r := NewRouter(core.New(), "")
	r.programsDir = programsDir

	names := []string{"../outside", `..\outside`, "sub/inside", `sub\inside`, filepath.Join(root, "outside")}
	for _, file := range []string{filepath.Join(root, "outside.json"), filepath.Join(programsDir, "sub", "inside.json")} {
		if err := os.WriteFile(file, []byte(`{}`), 0o644); err != nil {
			t.Fatal(err)
		}
		defer func() {
			if data, err := os.ReadFile(file); err != nil || string(data) != `{}` {
				t.Errorf("%s was touched: %q, %v", file, data, err)
			}
		}()
	}
	for _, name := range names {
		if path, ok := r.existingProgramFilePath(name); ok {
			t.Errorf("%q must not have a program file, got %s", name, path)
		}
		if err := r.writeProgramFile(name, kindProcess, core.Spec{}); err == nil {
			t.Errorf("%q must not be written", name)
		}
		if err := r.deleteProgramFile(name); err != nil {
			t.Errorf("%q has nothing to delete: %v", name, err)
		}
	}

	// A hand-written file may have a name that the API would not accept.
	if err := os.WriteFile(filepath.Join(programsDir, "my app.toml"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, ok := r.existingProgramFilePath("my app"); !ok {
		t.Error("a name with a space must still be found")
	}
}

func TestRegisterRefusesTooManyInstances(t *testing.T) {
	programsDir := t.TempDir()
	mgr := core.New()
	defer func() { _ = mgr.Shutdown() }()
	r := NewRouter(mgr, "")
	r.programsDir = programsDir

	rec := doReq(t, r.Handler(), http.MethodPost, "/register", core.Spec{Name: "web", Command: "true", Instances: math.MaxInt32})
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400, got %d: %s", rec.Code, rec.Body.String())
	}
	if entries, err := os.ReadDir(programsDir); err != nil || len(entries) != 0 {
		t.Fatalf("a refused process must not leave a program file: %v, %v", entries, err)
	}
}
