package config

import (
	"os"
	"path/filepath"
	"testing"
)

// `provisr serve config.toml` must give the same absolute paths as a full path
// does. The API rejects relative ones, so such a process could not be edited.
func TestRelativeConfigPathGivesAbsolutePaths(t *testing.T) {
	t.Chdir(t.TempDir())
	const text = "pid_dir = \"run\"\n[log]\ndir = \"logs\"\n" +
		"[[processes]]\ntype = \"process\"\n[processes.spec]\nname = \"a\"\ncommand = \"x\"\nwork_dir = \"w\"\n"
	if err := os.WriteFile("c.toml", []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
	c, err := LoadConfig("c.toml")
	if err != nil {
		t.Fatal(err)
	}
	s := c.Specs[0]
	for what, path := range map[string]string{
		"pid_file": s.PIDFile, "work_dir": s.WorkDir, "log dir": s.Log.File.Dir,
		"pid_dir": c.PIDDir, "programs directory": c.ResolvedProgramsDirectory,
	} {
		if !filepath.IsAbs(path) {
			t.Errorf("%s is relative: %q", what, path)
		}
	}
}
