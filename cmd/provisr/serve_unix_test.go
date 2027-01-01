//go:build !windows

package main

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestServe_SignalDuringStartupLeavesNothing(t *testing.T) {
	file := filepath.Join(t.TempDir(), "pid")
	config := writeServeConfig(t, "127.0.0.1:0", "echo $$ > "+file+"; exec sleep 60", `start_duration = "50s"`)
	served := make(chan error, 1)
	go func() { served <- runSimpleServeCommand(&ServeFlags{ConfigPath: config}, nil) }()

	var pid int
	for end := time.Now().Add(10 * time.Second); pid == 0; time.Sleep(20 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("the process did not start")
		}
		data, _ := os.ReadFile(file)
		pid, _ = strconv.Atoi(strings.TrimSpace(string(data)))
	}
	if err := syscall.Kill(os.Getpid(), syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-served:
		if err != nil {
			t.Errorf("serve = %v", err)
		}
	case <-time.After(20 * time.Second):
		t.Fatal("serve did not end")
	}
	if err := syscall.Kill(pid, 0); err == nil {
		t.Errorf("process %d is left behind", pid)
	}
}
