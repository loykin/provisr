package main

import (
	"fmt"
	"net"
	"os"
	"path/filepath"
	"testing"
)

// writeServeConfig describes a daemon at address with one process.
func writeServeConfig(t *testing.T, address, command, extra string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "config.toml")
	content := fmt.Sprintf("pid_dir = \"run\"\n[server]\nlisten = %q\nbase_path = \"/api\"\n"+
		"[[processes]]\ntype = \"process\"\n[processes.spec]\nname = \"worker\"\ncommand = %q\n%s\n", address, command, extra)
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestServe_TakenPortStartsNothing(t *testing.T) {
	taken, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = taken.Close() }()

	mark := filepath.ToSlash(filepath.Join(t.TempDir(), "started"))
	config := writeServeConfig(t, taken.Addr().String(), "echo x > "+mark, `start_duration = "300ms"`)
	if err := runSimpleServeCommand(&ServeFlags{ConfigPath: config}, nil); err == nil {
		t.Fatal("serve did not fail")
	}
	if _, err := os.Stat(mark); err == nil {
		t.Error("the process was started")
	}
}
