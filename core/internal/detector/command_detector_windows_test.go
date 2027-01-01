//go:build windows

package detector

import "testing"

func TestCommandDetectorAlive_Windows(t *testing.T) {
	// A command that exits 0 -> Alive true
	d := CommandDetector{Command: "cmd /c rem"}
	alive, err := d.Alive()
	if err != nil || !alive {
		t.Fatalf("cmd /c rem should be alive, got alive=%v err=%v", alive, err)
	}
	if d.Describe() != "cmd:cmd /c rem" {
		t.Fatalf("Describe mismatch: %q", d.Describe())
	}

	// A command that exits non-zero -> Alive false, nil error
	d = CommandDetector{Command: "cmd /c exit 3"}
	alive, err = d.Alive()
	if err != nil || alive {
		t.Fatalf("non-zero exit expected false,nil, got alive=%v err=%v", alive, err)
	}

	// Non-existent binary -> error
	d = CommandDetector{Command: "__definitely_not_exists__"}
	alive, err = d.Alive()
	if err == nil || alive {
		t.Fatalf("expected error for missing binary, got alive=%v err=%v", alive, err)
	}
}
