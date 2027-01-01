package detector

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/shirou/gopsutil/v4/process"
)

// The test process itself is the one to detect.
func TestPIDFileDetector_ComparesStartTime(t *testing.T) {
	pid := os.Getpid()
	created, err := (&process.Process{Pid: int32(pid)}).CreateTime()
	if err != nil {
		t.Fatal(err)
	}
	for _, tt := range []struct {
		start int64
		want  bool
	}{{created / 1000, true}, {created/1000 + 12345, false}} {
		path := filepath.Join(t.TempDir(), "demo.pid")
		content := fmt.Sprintf("%d\n{}\n{\"start_unix\":%d}", pid, tt.start)
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		alive, err := PIDFileDetector{PIDFile: path}.Alive()
		if err != nil || alive != tt.want {
			t.Errorf("start time %d: alive = %v, %v; want %v", tt.start, alive, err, tt.want)
		}
	}
	if alive, err := (PIDDetector{PID: pid}).Alive(); err != nil || !alive {
		t.Errorf("PIDDetector: %v, %v", alive, err)
	}
}

// Fuzz PIDFileDetector.Alive with various malformed inputs to ensure robustness
func FuzzPIDFileDetector_Alive(f *testing.F) {
	f.Add("123\n{}\n{\"start_unix\":1}", true)
	f.Add("not-a-number\n", false)
	f.Add("\n\n{}\n{\"start_unix\":1}\n", false)
	f.Fuzz(func(t *testing.T, content string, addNL bool) {
		dir := t.TempDir()
		pf := filepath.Join(dir, "fuzz.pid")
		if addNL {
			content += "\n"
		}
		_ = os.WriteFile(pf, []byte(content), 0o600)
		_, _ = (PIDFileDetector{PIDFile: pf}).Alive() // Should never panic
	})
}
