package process

import (
	"path/filepath"
	"testing"
)

func TestExpand(t *testing.T) {
	dir := filepath.Join("run", "v1.2")
	spec := Spec{Name: "web", Instances: 2, Env: []string{"A=1"}, PIDFile: filepath.Join(dir, "web.pid")}
	spec.Log.File.StdoutPath = filepath.Join(dir, "web.out.log")
	spec.Log.File.StderrPath = filepath.Join(dir, "errors")

	specs := spec.Expand()
	if len(specs) != 2 {
		t.Fatalf("got %d specs", len(specs))
	}
	second := specs[1]
	for got, want := range map[string]string{
		second.Name:                "web-2",
		second.PIDFile:             filepath.Join(dir, "web-2.pid"),
		second.Log.File.StdoutPath: filepath.Join(dir, "web.out-2.log"),
		second.Log.File.StderrPath: filepath.Join(dir, "errors-2"),
	} {
		if got != want {
			t.Errorf("got %q, want %q", got, want)
		}
	}
	if again := second.Expand(); len(again) != 1 || again[0].Name != second.Name || again[0].PIDFile != second.PIDFile {
		t.Errorf("an instance was expanded again: %+v", again)
	}
	specs[0].Env[0] = "A=2"
	if spec.Env[0] != "A=1" || specs[1].Env[0] != "A=1" {
		t.Error("instances share their environment")
	}
}

func TestExpand_SingleKeepsNameAndFiles(t *testing.T) {
	for _, n := range []int{0, 1} {
		spec := Spec{Name: "web", Instances: n, PIDFile: "web.pid"}
		if got := spec.Expand(); len(got) != 1 || got[0].Name != "web" || got[0].PIDFile != "web.pid" {
			t.Errorf("Instances %d: %+v", n, got)
		}
	}
}
