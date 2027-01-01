package job

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/loykin/provisr/core/observability"
)

// Manager finds jobs by name. Its lock only guards the map: nobody waits for a
// process while holding it.
type Manager struct {
	processes ProcessRunner

	mu     sync.RWMutex
	jobs   map[string]*Job
	closed bool
}

// NewManager creates a new job manager
func NewManager(processes ProcessRunner) *Manager {
	return &Manager{processes: processes, jobs: make(map[string]*Job)}
}

// CreateJob creates and starts a new job.
func (m *Manager) CreateJob(spec Spec) (*Job, error) {
	if err := spec.Validate(); err != nil {
		return nil, fmt.Errorf("invalid job spec: %w", err)
	}
	return m.replace(nil, spec)
}

// Run creates a job and returns once it is over. It stops the job when ctx is
// canceled. The finished job stays in the list. An error means that the job was
// not created, or that one of its processes did not end.
func (m *Manager) Run(ctx context.Context, spec Spec) (JobStatus, error) {
	if err := ctx.Err(); err != nil {
		return JobStatus{}, err
	}
	j, err := m.CreateJob(spec)
	if err != nil {
		return JobStatus{}, err
	}
	release := context.AfterFunc(ctx, func() { _ = j.Stop() })
	defer release()
	<-j.Done()
	return j.GetStatus(), j.Stop()
}

// replace starts spec in place of old, which is nil if the name must be free.
func (m *Manager) replace(old *Job, spec Spec) (*Job, error) {
	m.mu.Lock()
	switch {
	case m.closed:
		m.mu.Unlock()
		return nil, errors.New("job manager is shut down")
	case m.jobs[spec.Name] != old:
		m.mu.Unlock()
		if old == nil {
			return nil, fmt.Errorf("job %q already exists", spec.Name)
		}
		return nil, fmt.Errorf("job %q was deleted or replaced in the meantime", spec.Name)
	}
	j := start(spec, m.processes)
	m.jobs[spec.Name] = j
	m.mu.Unlock()

	if old != nil {
		m.Observe(observability.Event{Kind: observability.JobDeleted, Name: spec.Name})
	}
	m.Observe(observability.Event{Kind: observability.JobStarted, Name: spec.Name, Phase: string(JobPhaseRunning)})

	if ttl := spec.TTLSecondsAfterFinished; ttl != nil {
		go func() {
			<-j.Done()
			time.AfterFunc(time.Duration(*ttl)*time.Second, func() { m.forget(spec.Name, j) })
		}()
	}
	return j, nil
}

// forget removes j, unless its name belongs to another job by now. It returns
// whether j was removed.
func (m *Manager) forget(name string, j *Job) bool {
	m.mu.Lock()
	found := m.jobs[name] == j
	if found {
		delete(m.jobs, name)
	}
	m.mu.Unlock()
	if found {
		m.Observe(observability.Event{Kind: observability.JobDeleted, Name: name})
		slog.Info("Job deleted", "name", name)
	}
	return found
}

// GetJob retrieves a job by name
func (m *Manager) GetJob(name string) (*Job, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	job, exists := m.jobs[name]
	return job, exists
}

// ListJobs returns all jobs
func (m *Manager) ListJobs() map[string]*Job {
	m.mu.RLock()
	defer m.mu.RUnlock()

	jobs := make(map[string]*Job)
	for name, job := range m.jobs {
		jobs[name] = job
	}
	return jobs
}

// GetJobStatus returns status for all jobs
func (m *Manager) GetJobStatus() map[string]JobStatus {
	status := make(map[string]JobStatus)
	for name, job := range m.ListJobs() {
		status[name] = job.GetStatus()
	}
	return status
}

// UpdateJob stops a job and starts it again with a new spec. The new one is not
// started while a process of the old one is still running.
func (m *Manager) UpdateJob(name string, spec Spec) error {
	if spec.Name != name {
		return fmt.Errorf("job name cannot be changed from %q to %q", name, spec.Name)
	}
	if err := spec.Validate(); err != nil {
		return fmt.Errorf("invalid job spec: %w", err)
	}
	old, exists := m.GetJob(name)
	if !exists {
		return fmt.Errorf("job %q not found", name)
	}
	if err := old.Stop(); err != nil {
		return fmt.Errorf("job %q was stopped but not updated: %w", name, err)
	}
	_, err := m.replace(old, spec)
	return err
}

// DeleteJob stops a job and removes it, also if it is updated at the same time.
// An error means that one of its processes did not end; it can still be found
// among the processes.
func (m *Manager) DeleteJob(name string) error {
	j, exists := m.GetJob(name)
	if !exists {
		return fmt.Errorf("job %q not found", name)
	}
	err := j.Stop()
	for !m.forget(name, j) {
		// An update put a new version in its place while j was stopping.
		if j, exists = m.GetJob(name); !exists {
			break
		}
		err = j.Stop()
	}
	if err != nil {
		return fmt.Errorf("job %q was deleted: %w", name, err)
	}
	return nil
}

func (m *Manager) Observe(event observability.Event) { m.processes.Observe(event) }

// Shutdown stops all jobs at the same time. No job can be created afterwards.
func (m *Manager) Shutdown() error {
	m.mu.Lock()
	jobs := m.jobs
	m.jobs, m.closed = make(map[string]*Job), true
	m.mu.Unlock()

	var (
		stopping sync.WaitGroup
		mu       sync.Mutex
		errs     []error
	)
	for name, j := range jobs {
		stopping.Go(func() {
			if err := j.Stop(); err != nil {
				mu.Lock()
				defer mu.Unlock()
				errs = append(errs, fmt.Errorf("stop job %q: %w", name, err))
			}
		})
	}
	stopping.Wait()
	return errors.Join(errs...)
}
