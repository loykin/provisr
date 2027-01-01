//go:build windows

package manager

import (
	"runtime"
	"testing"
	"time"

	"github.com/loykin/provisr/core/internal/process"
)

// TestDetectAliveFalsePositiveInManager_Windows provides Windows-specific implementation
// This test acknowledges Windows process timing differences and tests accordingly
func TestDetectAliveFalsePositiveInManager_Windows(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping integration test")
	}

	// Use a more Windows-friendly approach
	spec := process.Spec{
		Name:        "test-false-positive-windows",
		Command:     `cmd /c "echo Starting && ping -n 15 127.0.0.1 >nul"`, // ~15 seconds
		AutoRestart: false,
	}

	envMerger := func(spec process.Spec) []string { return spec.Env }

	mp := NewManagedProcess(spec, envMerger)
	defer func() { _ = mp.Stop(5 * time.Second) }()

	// Start the process
	startCmd := command{action: ActionStart, spec: spec, reply: make(chan error, 1)}
	mp.cmdChan <- startCmd
	err := <-startCmd.reply
	if err != nil {
		t.Fatalf("Failed to start process: %v", err)
	}

	// Wait longer for Windows process stabilization
	time.Sleep(1 * time.Second)

	// The command runs for about 15 seconds, so an early exit is a failure.
	status := mp.Status()
	if !status.Running {
		t.Fatalf("process exited early: %+v", status)
	}

	initialPID := status.PID
	t.Logf("Started process with PID: %d", initialPID)

	// Test DetectAlive multiple times
	for i := 1; i <= 5; i++ {
		time.Sleep(1 * time.Second)

		// Call DetectAlive through the status check
		currentStatus := mp.Status()

		if !currentStatus.Running {
			t.Logf("Process stopped during test iteration %d", i)
			break
		}

		t.Logf("DetectAlive attempt %d: alive=%v, PID=%d", i, currentStatus.Running, currentStatus.PID)
	}

	t.Log("✓ Windows-specific DetectAlive test completed successfully")
}

// TestManagedProcessNoAutoRestart_Windows provides Windows-specific implementation
func TestManagedProcessNoAutoRestart_Windows(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping no auto-restart test")
	}

	spec := process.Spec{
		Name:        "test-no-restart-windows",
		Command:     `cmd /c "echo Starting && ping -n 8 127.0.0.1 >nul"`, // ~8 seconds
		AutoRestart: false,
	}

	envMerger := func(spec process.Spec) []string { return spec.Env }

	mp := NewManagedProcess(spec, envMerger)
	defer func() { _ = mp.Stop(2 * time.Second) }()

	// Start the process
	startCmd := command{action: ActionStart, spec: spec, reply: make(chan error, 1)}
	mp.cmdChan <- startCmd
	err := <-startCmd.reply
	if err != nil {
		t.Fatalf("Failed to start process: %v", err)
	}

	// Wait longer for Windows process stabilization
	time.Sleep(1 * time.Second)

	// The command runs for about 8 seconds, so an early exit is a failure.
	status := mp.Status()
	if !status.Running {
		t.Fatalf("process exited early: %+v", status)
	}

	initialPID := status.PID
	initialRestarts := status.Restarts
	t.Logf("Initial state: PID=%d, Restarts=%d", initialPID, initialRestarts)

	// Kill the process and verify no restart occurs
	err = killProcessForTest(initialPID)
	if err != nil {
		t.Fatalf("Failed to kill process: %v", err)
	}
	t.Logf("Killed process PID %d", initialPID)

	// Wait for process to be detected as dead
	time.Sleep(2 * time.Second)

	// Check final state
	finalStatus := mp.Status()
	t.Logf("Final state: PID=%d, Running=%v, Restarts=%d", finalStatus.PID, finalStatus.Running, finalStatus.Restarts)

	// Verify no restart occurred
	if finalStatus.Restarts != initialRestarts {
		t.Errorf("Expected restarts to remain %d, got %d", initialRestarts, finalStatus.Restarts)
	}

	if finalStatus.Running {
		t.Error("Expected process to stay dead with AutoRestart=false")
	}

	t.Log("✓ Correctly did NOT auto-restart when AutoRestart=false")
}

func init() {
	// Ensure this test only runs on Windows
	if runtime.GOOS != "windows" {
		panic("This test file should only be compiled on Windows")
	}
}
