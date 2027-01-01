// Package testproc turns a test binary into the small programs that process
// supervision tests need, so the same contract can be checked on every OS
// without depending on sh, sleep or ping. Only tests may import it.
package testproc

import (
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strconv"
	"syscall"
	"testing"
	"time"
)

const (
	modeEnv = "TESTPROC_MODE"
	fileEnv = "TESTPROC_FILE"

	beatInterval = 50 * time.Millisecond
	maxLifetime  = 20 * time.Second
)

// Mode selects what the re-executed test binary does.
type Mode string

const (
	// Beat appends one byte to the file every 50ms while it is alive.
	Beat Mode = "beat"
	// Once appends one byte and exits 0.
	Once Mode = "once"
	// Fail appends one byte and exits 1.
	Fail Mode = "fail"
	// Parent starts a Beat child and waits.
	Parent Mode = "parent"
	// OrphanFail starts a Beat child that keeps the output pipes open, and exits
	// 7 once the child is running.
	OrphanFail Mode = "orphan-fail"
	// OrphanStubborn is OrphanFail with a Stubborn child.
	OrphanStubborn Mode = "orphan-stubborn"
	// Stubborn is Beat, but ignores every request to terminate.
	Stubborn Mode = "stubborn"
	// Print writes "out" and "err" to the two outputs and exits 3.
	Print Mode = "print"
	// Graceful appends one byte when ready and a second one when it is asked
	// to terminate, then exits 0.
	Graceful Mode = "graceful"
	// Sleep waits two seconds and exits 0.
	Sleep Mode = "sleep"
	// SleepOnce waits half a second, appends one byte and exits 0.
	SleepOnce Mode = "sleep-once"
)

// Main is the TestMain of every package that uses this one. The programs cannot
// run from an init function: until all of those have returned, Go does not
// deliver console events on Windows.
func Main(m *testing.M) {
	if mode := Mode(os.Getenv(modeEnv)); mode != "" {
		os.Exit(run(mode, os.Getenv(fileEnv)))
	}
	os.Exit(m.Run())
}

func run(mode Mode, file string) int {
	switch mode {
	case Beat, Stubborn:
		if mode == Stubborn {
			// Ignoring CTRL_BREAK_EVENT needs a handler on Windows.
			signal.Notify(make(chan os.Signal, 1), os.Interrupt, syscall.SIGTERM)
		}
		for end := time.Now().Add(maxLifetime); time.Now().Before(end) && !released(file); {
			mark(file)
			time.Sleep(beatInterval)
		}
	case Once:
		mark(file)
	case Fail:
		mark(file)
		return 1
	case Print:
		_, _ = os.Stdout.WriteString("out")
		_, _ = os.Stderr.WriteString("err")
		return 3
	case Parent, OrphanFail, OrphanStubborn:
		childMode := Beat
		if mode == OrphanStubborn {
			childMode = Stubborn
		}
		child := exec.Command(os.Args[0])
		child.Env = append(os.Environ(), modeEnv+"="+string(childMode))
		child.Stdout, child.Stderr = os.Stdout, os.Stderr
		if err := child.Start(); err != nil {
			return 2
		}
		if mode != Parent {
			for end := time.Now().Add(maxLifetime); time.Now().Before(end); time.Sleep(beatInterval / 5) {
				if _, err := os.Stat(file); err == nil {
					break
				}
			}
			return 7
		}
		waitReleased(file)
	case Graceful:
		stop := make(chan os.Signal, 1)
		signal.Notify(stop, os.Interrupt, syscall.SIGTERM)
		mark(file)
		select {
		case <-stop:
			mark(file)
		case <-time.After(maxLifetime):
		}
	case Sleep:
		time.Sleep(2 * time.Second)
	case SleepOnce:
		time.Sleep(500 * time.Millisecond)
		mark(file)
	default:
		return 3
	}
	return 0
}

// mark reopens the file each time so a running program never blocks removal
// of the test's temporary directory on Windows.
func mark(file string) {
	f, err := os.OpenFile(file, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return
	}
	_, _ = f.WriteString(".")
	_ = f.Close()
}

func released(file string) bool {
	_, err := os.Stat(file + ".release")
	return err == nil
}

func waitReleased(file string) {
	for end := time.Now().Add(maxLifetime); time.Now().Before(end) && !released(file); {
		time.Sleep(beatInterval)
	}
}

// Program is one helper program and the file it reports through.
type Program struct {
	mode Mode
	file string
}

// New prepares a helper program. Whatever the code under test leaves running
// is released when the test ends.
func New(t *testing.T, mode Mode) Program {
	t.Helper()
	p := Program{mode: mode, file: filepath.Join(t.TempDir(), "marks")}
	t.Cleanup(func() {
		_ = os.WriteFile(p.file+".release", nil, 0o600)
		time.Sleep(4 * beatInterval)
	})
	return p
}

// Args is the command as an argument list.
func (p Program) Args() []string { return []string{os.Args[0]} }

// Path is the command for a shell, without quotes.
func (p Program) Path() string { return filepath.ToSlash(os.Args[0]) }

// Shell is the command as a quoted string for a shell.
func (p Program) Shell() string { return strconv.Quote(p.Path()) }

// Env selects the behavior of the program.
func (p Program) Env() []string {
	return []string{modeEnv + "=" + string(p.mode), fileEnv + "=" + p.file}
}

// Marks is how many bytes the program has written so far.
func (p Program) Marks() int {
	info, err := os.Stat(p.file)
	if err != nil {
		return 0
	}
	return int(info.Size())
}

// WaitMarks waits until the program has written at least n bytes.
func (p Program) WaitMarks(t *testing.T, n int) {
	t.Helper()
	for end := time.Now().Add(10 * time.Second); time.Now().Before(end); {
		if p.Marks() >= n {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("%s program wrote %d marks, want at least %d", p.mode, p.Marks(), n)
}

// Beating reports whether a Beat program is still alive.
func (p Program) Beating() bool {
	before := p.Marks()
	time.Sleep(10 * beatInterval)
	return p.Marks() > before
}
