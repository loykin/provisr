package manager

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"reflect"
	"time"

	"github.com/loykin/provisr/core/history"
	"github.com/loykin/provisr/core/internal/instance"
	"github.com/loykin/provisr/core/internal/logger"
	"github.com/loykin/provisr/core/internal/process"
	"github.com/loykin/provisr/core/observability"
)

// launch prepares everything around one execution and starts it.
func (s *Supervisor) launch(spec process.Spec) (*instance.Instance, error) {
	cmd := spec.BuildCommand()
	cmd.Dir = spec.WorkDir
	if env := s.envMerger(spec); len(env) > 0 {
		cmd.Env = env
	}

	options := instance.Options{Detached: spec.Detached}
	if spec.Detached {
		// Nobody would read its output after provisr ends.
		if spec.Log.File.Dir != "" {
			slog.Warn("Detached processes do not support logging", "process", spec.Name)
		}
	} else {
		stdout, stderr := s.files.open(spec)
		options.Stdout = process.NewLineTeeWriter(s.logs, "stdout", stdout)
		options.Stderr = process.NewLineTeeWriter(s.logs, "stderr", stderr)
	}

	i, err := instance.Launch(cmd, options)
	if err != nil {
		s.files.release()
		return nil, err
	}
	if spec.PIDFile != "" {
		if err := process.WritePIDFile(spec.PIDFile, i.PID(), spec, i.StartedAt()); err != nil {
			slog.Warn("Failed to write PID file", "file", spec.PIDFile, "error", err)
		}
	}
	return i, nil
}

// findRunning looks for the process recorded in the PID file of spec. It
// returns a nil instance when there is none, and the spec that applies.
func findRunning(spec process.Spec) (*instance.Instance, process.Spec, error) {
	if spec.PIDFile == "" {
		return nil, spec, nil
	}
	pid, saved, meta, err := process.ReadPIDFile(spec.PIDFile)
	if err != nil {
		var unreadable *os.PathError
		if errors.As(err, &unreadable) && !os.IsNotExist(err) {
			return nil, spec, fmt.Errorf("reading PID file: %w", err)
		}
		return nil, spec, nil // no file, or not one of ours
	}
	i, err := instance.Adopt(pid, meta.StartUnix)
	if errors.Is(err, instance.ErrNotRunning) {
		return nil, spec, nil
	}
	if err != nil {
		return nil, spec, err
	}
	// Every later start uses the configuration of today. The file only helps out
	// when the caller does not know the command.
	if spec.HasCommand() {
		return i, spec, nil
	}
	saved.Name = spec.Name
	saved.Instances = 1
	saved.PIDFile = spec.PIDFile
	saved.InlineConfig = spec.InlineConfig // not part of the file
	return i, *saved, nil
}

// logFiles are the log files of a process. They outlive one execution because
// every rotating writer keeps a goroutine for good.
type logFiles struct {
	name           string
	config         logger.Config
	stdout, stderr io.WriteCloser
}

func (f *logFiles) open(spec process.Spec) (stdout, stderr io.Writer) {
	if f.name != spec.Name || !reflect.DeepEqual(f.config, spec.Log) {
		f.close()
		if dir := spec.Log.File.Dir; dir != "" {
			if err := os.MkdirAll(dir, 0o750); err != nil {
				slog.Warn("Failed to create log directory", "dir", dir, "error", err)
			}
		}
		f.name, f.config = spec.Name, spec.Log
		f.stdout, f.stderr, _ = spec.Log.ProcessWriters(spec.Name)
	}
	// A nil WriteCloser becomes a nil Writer.
	return f.stdout, f.stderr
}

// release closes the files. Writing again reopens them.
func (f *logFiles) release() {
	for _, w := range []io.WriteCloser{f.stdout, f.stderr} {
		if w == nil {
			continue
		}
		if err := w.Close(); err != nil {
			slog.Warn("Failed to close log file", "process", f.name, "error", err)
		}
	}
}

func (f *logFiles) close() {
	f.release()
	*f = logFiles{}
}

func (s *Supervisor) recordStart(spec process.Spec, i *instance.Instance) {
	s.emitter.Emit(observability.Event{Kind: observability.ProcessStarted, Name: spec.Name})
	s.record(history.EventStart, "running", spec, i.PID())
}

func (s *Supervisor) recordStop(spec process.Spec, i *instance.Instance, asked bool) {
	last := "stopped"
	if i.Exit().Err != nil && !asked {
		last = "failed"
	}
	s.record(history.EventStop, last, spec, i.PID())
	if asked {
		s.emitter.Emit(observability.Event{Kind: observability.ProcessStopped, Name: spec.Name})
	}
}

func (s *Supervisor) record(kind history.EventType, last string, spec process.Spec, pid int) {
	s.mu.Lock()
	sinks := s.history
	s.mu.Unlock()
	if len(sinks) == 0 {
		return
	}
	now := time.Now().UTC()
	record := history.Record{Name: spec.Name, PID: pid, LastStatus: last, UpdatedAt: now}
	if b, err := json.Marshal(spec); err == nil {
		record.SpecJSON = string(b)
	}
	for _, sink := range sinks {
		_ = sink.Send(context.Background(), history.Event{Type: kind, OccurredAt: now, Record: record})
	}
}
