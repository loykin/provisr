package cronjob

import (
	"errors"
	"fmt"
	"log/slog"
	"sync"

	"github.com/loykin/provisr/core/observability"
)

// Manager finds cronjobs by name. Its lock only guards the map: nobody waits for
// a job while holding it.
type Manager struct {
	jobs JobRunner

	mu       sync.RWMutex
	cronJobs map[string]*CronJob
	closed   bool
}

// NewManager creates a cronjob manager backed by a shared job manager, so
// scheduled jobs and ad-hoc jobs are visible through the same inventory.
func NewManager(jobs JobRunner) *Manager {
	return &Manager{jobs: jobs, cronJobs: make(map[string]*CronJob)}
}

// CreateCronJob creates and starts a new cronjob
func (m *Manager) CreateCronJob(spec CronJobSpec) (*CronJob, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return nil, errors.New("cronjob manager is shut down")
	}
	if _, exists := m.cronJobs[spec.Name]; exists {
		return nil, fmt.Errorf("cronjob %q already exists", spec.Name)
	}
	c, err := NewCronJob(spec, m.jobs)
	if err != nil {
		return nil, fmt.Errorf("invalid cronjob spec: %w", err)
	}
	m.cronJobs[spec.Name] = c
	m.jobs.Observe(observability.Event{Kind: observability.CronJobActivated, Name: spec.Name})
	slog.Info("CronJob created and started", "name", spec.Name, "schedule", spec.Schedule)
	return c, nil
}

// GetCronJob retrieves a cronjob by name
func (m *Manager) GetCronJob(name string) (*CronJob, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	c, exists := m.cronJobs[name]
	return c, exists
}

func (m *Manager) find(name string) (*CronJob, error) {
	c, exists := m.GetCronJob(name)
	if !exists {
		return nil, fmt.Errorf("cronjob %q not found", name)
	}
	return c, nil
}

// ListCronJobs returns all cronjobs
func (m *Manager) ListCronJobs() map[string]*CronJob {
	m.mu.RLock()
	defer m.mu.RUnlock()

	cronJobs := make(map[string]*CronJob)
	for name, c := range m.cronJobs {
		cronJobs[name] = c
	}
	return cronJobs
}

// GetCronJobStatus returns status for all cronjobs
func (m *Manager) GetCronJobStatus() map[string]CronJobStatus {
	status := make(map[string]CronJobStatus)
	for name, c := range m.ListCronJobs() {
		status[name] = c.GetStatus()
	}
	return status
}

// UpdateCronJob changes the spec of a cronjob. Nothing changes if the new one is
// invalid. Running jobs finish with the old spec.
func (m *Manager) UpdateCronJob(name string, spec CronJobSpec) error {
	c, err := m.find(name)
	if err != nil {
		return err
	}
	if spec.Name != name {
		return fmt.Errorf("cronjob name cannot be changed from %q to %q", name, spec.Name)
	}
	if err := c.Update(spec); err != nil {
		return fmt.Errorf("update cronjob %q: %w", name, err)
	}
	slog.Info("CronJob updated", "name", name)
	return nil
}

// SuspendCronJob suspends a cronjob
func (m *Manager) SuspendCronJob(name string) error {
	c, err := m.find(name)
	if err != nil {
		return err
	}
	return c.Suspend()
}

// ResumeCronJob resumes a cronjob
func (m *Manager) ResumeCronJob(name string) error {
	c, err := m.find(name)
	if err != nil {
		return err
	}
	return c.Resume()
}

// DeleteCronJob stops a cronjob and its jobs, and removes them. An error means
// that a process did not end; it can still be found among the processes.
func (m *Manager) DeleteCronJob(name string) error {
	c, err := m.find(name)
	if err != nil {
		return err
	}
	err = c.Stop()

	m.mu.Lock()
	found := m.cronJobs[name] == c
	if found {
		delete(m.cronJobs, name)
	}
	m.mu.Unlock()
	if found {
		m.jobs.Observe(observability.Event{Kind: observability.CronJobDeactivated, Name: name})
		slog.Info("CronJob deleted", "name", name)
	}
	if err != nil {
		return fmt.Errorf("cronjob %q was deleted: %w", name, err)
	}
	return nil
}

// Shutdown stops all cronjobs at the same time. None can be created afterwards.
func (m *Manager) Shutdown() error {
	m.mu.Lock()
	cronJobs := m.cronJobs
	m.cronJobs, m.closed = make(map[string]*CronJob), true
	m.mu.Unlock()

	var (
		stopping sync.WaitGroup
		mu       sync.Mutex
		errs     []error
	)
	for name, c := range cronJobs {
		stopping.Go(func() {
			if err := c.Stop(); err != nil {
				mu.Lock()
				defer mu.Unlock()
				errs = append(errs, fmt.Errorf("stop cronjob %q: %w", name, err))
			}
		})
	}
	stopping.Wait()
	return errors.Join(errs...)
}
