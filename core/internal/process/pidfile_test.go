package process

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestPIDFile_RoundTrip(t *testing.T) {
	path := filepath.Join(t.TempDir(), "run", "web.pid")
	spec := Spec{Name: "web", Command: "serve --port 1", PIDFile: path}
	started := time.Unix(1_700_000_000, 123)
	if err := WritePIDFile(path, 42, spec, started); err != nil {
		t.Fatal(err)
	}
	pid, saved, meta, err := ReadPIDFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if pid != 42 || saved.Name != spec.Name || saved.Command != spec.Command || meta.StartUnix != started.Unix() {
		t.Fatalf("read back %d, %+v, %+v", pid, saved, meta)
	}
	RemovePIDFile(path)
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("file is still there: %v", err)
	}
	RemovePIDFile(path) // nothing to do is fine
	RemovePIDFile("")
}

func TestReadPIDFile_RejectsOtherContent(t *testing.T) {
	for name, content := range map[string]string{
		"empty":          "",
		"only a PID":     "42\n",
		"not a PID":      "abc\n{}\n{\"start_unix\":1}\n",
		"zero PID":       "0\n{}\n{\"start_unix\":1}\n",
		"malformed spec": "42\n{not json}\n{\"start_unix\":1}\n",
		"malformed meta": "42\n{}\n{not json}\n",
		"no start time":  "42\n{}\n{}\n",
	} {
		path := filepath.Join(t.TempDir(), "x.pid")
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, _, _, err := ReadPIDFile(path); err == nil {
			t.Errorf("%s: no error", name)
		}
	}
}
