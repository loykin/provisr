package manager

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/loykin/provisr/core/history"
	"github.com/loykin/provisr/core/internal/env"
	"github.com/loykin/provisr/core/internal/process"
	"github.com/loykin/provisr/core/observability"
	"github.com/loykin/provisr/core/stats"
)

// shutdownWait is how long processes may clean up when nobody says otherwise.
const shutdownWait = 3 * time.Second

// runWait is the same for a process that Run has to stop.
const runWait = 5 * time.Second

// Manager is the public face of process control. It picks the processes a call is
// about from the registry and passes the call on to their supervisors.
type Manager struct {
	registry *registry

	// Manager-level state (protected by mu)
	mu     sync.RWMutex
	groups map[string]InstanceGroup

	// Shared resources
	envManager       *env.Env
	metricsCollector stats.Collector
	metricsCtx       context.Context
	metricsCancel    context.CancelFunc
	shared           shared
}

// NewManager creates a new manager
func NewManager() *Manager {
	ctx, cancel := context.WithCancel(context.Background())
	m := &Manager{
		groups:        make(map[string]InstanceGroup),
		envManager:    env.New(),
		metricsCtx:    ctx,
		metricsCancel: cancel,
	}
	m.shared = shared{
		envMerger: m.mergeEnv,
		emitter:   observability.NewEmitter(),
		history:   &recorder{},
		async:     newAsyncHooks(),
	}
	m.registry = newRegistry(func(spec process.Spec) *Supervisor { return newSupervisor(spec, m.shared) })
	return m
}

func (m *Manager) SetObservers(observers ...observability.Observer) {
	m.shared.emitter.SetObservers(observers...)
}

func (m *Manager) Observe(event observability.Event) { m.shared.emitter.Emit(event) }

// SetGlobalEnv configures global environment variables
func (m *Manager) SetGlobalEnv(kvs []string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	newEnv := m.envManager
	for _, kv := range kvs {
		if idx := strings.IndexByte(kv, '='); idx >= 0 {
			key := kv[:idx]
			value := kv[idx+1:]
			newEnv = newEnv.WithSet(key, value)
		}
	}

	m.envManager = newEnv
}

// SetHistorySinks replaces the history sinks. Events reach them in order, but
// after the fact; Shutdown waits for the last ones.
func (m *Manager) SetHistorySinks(sinks ...history.Sink) { m.shared.history.set(sinks...) }

// SetProcessMetricsCollector configures the process metrics collector
func (m *Manager) SetProcessMetricsCollector(collector stats.Collector) error {
	m.mu.Lock()
	m.metricsCollector = collector
	m.mu.Unlock()

	if collector != nil && collector.IsEnabled() {
		return collector.Start(m.metricsCtx, m.getProcessPIDs)
	}
	return nil
}

// getProcessPIDs returns a map of process names to PIDs for metrics collection
func (m *Manager) getProcessPIDs() map[string]int32 {
	result := make(map[string]int32)
	for _, p := range m.registry.find("") {
		status := p.Status()
		if status.Running && status.PID > 0 {
			// Ensure PID fits in int32 range before conversion
			if status.PID <= 2147483647 {
				result[p.name] = int32(status.PID)
			}
		}
	}
	return result
}

// Register registers and starts a process, or all of its instances. If the name
// is already registered, those that do not run are started with this spec. A
// process that could not be started stays registered.
func (m *Manager) Register(spec process.Spec) error { return m.register(spec, &launch{m: m}) }

// RegisterAll is Register for several specs, in order. If one of them fails,
// what this call started is stopped again, and nothing else.
func (m *Manager) RegisterAll(specs []process.Spec) error {
	l := &launch{m: m}
	for _, spec := range specs {
		if err := m.register(spec, l); err != nil {
			return errors.Join(fmt.Errorf("%s: %w", spec.Name, err), stop(l.started, shutdownWait))
		}
	}
	return nil
}

func (m *Manager) register(spec process.Spec, l *launch) error {
	if err := spec.Validate(); err != nil {
		return err
	}
	s, members, err := m.registry.addOrFind(spec)
	if err != nil {
		return err
	}
	if want := max(spec.Instances, 1); len(members) != want {
		return fmt.Errorf("process %q is already registered with %d instances, not %d", s.base, len(members), want)
	}
	if !slices.ContainsFunc(members, func(p *member) bool { return p.Status().State != "running" }) {
		return nil
	}
	return l.startAll(m.registry.assign(s, spec))
}

// RegisterN registers and starts all instances of a process that is not
// registered yet. If one of them does not start, none stays.
func (m *Manager) RegisterN(spec process.Spec) error {
	if err := spec.Validate(); err != nil {
		return err
	}
	_, added, err := m.registry.add(spec)
	if err != nil {
		return err
	}
	if err := m.startAll(added); err != nil {
		return errors.Join(err, m.remove(added, shutdownWait))
	}
	return nil
}

// Run runs spec once and returns when nothing of it is left: the process has
// ended and is not registered any more. It returns nil if the process finished
// successfully. When ctx is canceled the process is stopped.
//
// If it does not even end by force, Run returns instance.ErrStillRunning and the
// process stays registered.
func (m *Manager) Run(ctx context.Context, spec process.Spec) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	spec.Instances, spec.AutoRestart = 1, false
	if err := spec.Validate(); err != nil {
		return err
	}
	_, added, err := m.registry.add(spec)
	if err != nil {
		return err
	}
	p := added[0]
	ended := make(chan error, 1)
	go func() {
		err := p.Supervisor.Start(spec)
		if err == nil {
			err = p.Wait()
		}
		ended <- err
	}()
	select {
	case err := <-ended:
		ended <- err
	case <-ctx.Done():
	}
	// This ends the supervisor, so a start that comes later is refused.
	if err := m.remove(added, runWait); err != nil {
		return err
	}
	return <-ended
}

// Start starts an already registered process without creating a new one
func (m *Manager) Start(name string) error {
	p, err := m.registry.process(name)
	if err != nil {
		return err
	}
	return m.start(p)
}

func (m *Manager) start(p *member) error { return (&launch{m: m}).start(p, nil) }

func (m *Manager) startAll(members []*member) error { return (&launch{m: m}).startAll(members) }

// launch is what one call starts, dependencies included.
type launch struct {
	m       *Manager
	blocked map[*member]error // not to be started, and why
	started []*member         // wanted only since this call
}

// startAll starts members in order, up to the first that fails.
func (l *launch) startAll(members []*member) error {
	for _, p := range members {
		if err := l.start(p, nil); err != nil {
			return err
		}
	}
	return nil
}

// start starts p after the processes it depends on. path leads from the first
// process to p.
func (l *launch) start(p *member, path []string) error {
	if slices.Contains(path, p.name) {
		return fmt.Errorf("process dependency cycle: %s", strings.Join(append(path, p.name), " -> "))
	}
	if err := l.blocked[p]; err != nil {
		return err
	}
	path = append(slices.Clip(path), p.name)

	spec := l.m.registry.specOf(p)
	for _, name := range spec.DependsOn {
		dependencies := l.m.registry.find(name)
		if len(dependencies) == 0 {
			return fmt.Errorf("process %q: dependency %q is not registered", p.name, name)
		}
		for _, dependency := range dependencies {
			if err := l.start(dependency, path); err != nil {
				return fmt.Errorf("process %q: dependency %q failed: %w", p.name, dependency.name, err)
			}
		}
	}

	// What the caller asked for is not to be started twice at once.
	asked := len(path) == 1
	if asked && p.Status().State == "running" {
		return nil
	}
	mine, err := p.Supervisor.start(spec, !asked)
	if mine {
		l.started = append(l.started, p)
	}
	if err != nil {
		return fmt.Errorf("start process %q: %w", p.name, err)
	}
	return nil
}

// stop stops members at the same time. They stay registered.
func stop(members []*member, wait time.Duration) error {
	return forEach(members, func(p *member) error { return p.Supervisor.Stop(wait) })
}

// remove stops members at the same time and forgets those that have ended. One
// that could not be stopped stays registered, so that it can be tried again.
func (m *Manager) remove(members []*member, wait time.Duration) error {
	return forEach(members, func(p *member) error {
		if err := p.Remove(wait); err != nil {
			return fmt.Errorf("remove process %q: %w", p.name, err)
		}
		m.registry.drop(p)
		return nil
	})
}

func forEach(members []*member, f func(*member) error) error {
	errs := make([]error, len(members))
	var running sync.WaitGroup
	for i, p := range members {
		running.Go(func() { errs[i] = f(p) })
	}
	running.Wait()
	return errors.Join(errs...)
}

// GetSpec returns the spec that name was registered with, e.g. so a caller can
// prefill an edit form before calling UpdateInstances. Name may be a process or
// a base name. Instances and files are those of the whole set.
func (m *Manager) GetSpec(name string) (process.Spec, error) {
	_, spec, _, err := m.registry.setOf(name)
	if err != nil {
		return process.Spec{}, err
	}
	spec.Name = name
	return spec, nil
}

// Recover takes over the process recorded in spec.PIDFile, or registers it as
// stopped if that one has ended. The process is never started. Call this once
// at startup to re-attach to processes that survived a provisr restart without
// triggering unwanted restarts of already-dead processes.
//
// The next start uses spec. If spec has no command, a process that is taken over
// keeps the spec in its PID file.
//
// It fails when it cannot find out whether the process runs, which includes
// that one of spec.Detectors sees it running without a PID file to control it
// by. It is registered as stopped then.
func (m *Manager) Recover(spec process.Spec) error {
	s, _, err := m.registry.addOrFind(spec)
	if err != nil {
		return err
	}
	if _, err := m.registry.extend(s, spec.Expand()); err != nil {
		return err
	}
	return forEach(m.registry.assign(s, spec), func(p *member) error {
		running, err := m.recover(p)
		if err != nil {
			return fmt.Errorf("recover %q: %w", p.name, err)
		}
		if running {
			return nil
		}
		for _, d := range spec.Detectors {
			if alive, _ := d.Alive(); alive {
				return fmt.Errorf("recover %q: running according to %s, but not under control of provisr", p.name, d.Describe())
			}
		}
		return nil
	})
}

func (m *Manager) recover(p *member) (running bool, err error) {
	spec := m.registry.specOf(p)
	running, err = p.Supervisor.Recover(spec)
	if running && !spec.HasCommand() && spec.Name == p.set.base {
		m.registry.assign(p.set, p.Supervisor.GetSpec())
	}
	return running, err
}

// Update replaces the spec of an already-registered process and immediately
// restarts it under the new spec. If that fails the old one is restored. Use
// UpdateInstances for a process with several instances.
func (m *Manager) Update(spec process.Spec, wait time.Duration) error {
	base, _, _, err := m.registry.setOf(spec.Name)
	if err != nil {
		return err
	}
	if base != spec.Name {
		return fmt.Errorf("process %q is an instance of %q and cannot be updated alone", spec.Name, base)
	}
	_, err = m.UpdateInstances(base, spec, wait)
	return err
}

// ProcessBase returns the persisted/base identity for a registered instance.
func (m *Manager) ProcessBase(name string) (string, error) {
	base, _, _, err := m.registry.setOf(name)
	return base, err
}

// ProcessBases returns the base names of the processes that pattern means. See
// StartAll for patterns.
func (m *Manager) ProcessBases(pattern string) []string { return m.registry.bases(pattern) }

// UpdateInstances replaces the spec of the set that currentName belongs to and
// restarts it, with as many instances as spec says. If the new spec does not
// start, the set is restored as it was. It returns the base name used for
// persistence.
func (m *Manager) UpdateInstances(currentName string, spec process.Spec, wait time.Duration) (string, error) {
	s, oldSpec, old, err := m.registry.beginUpdate(currentName)
	if err != nil {
		return "", err
	}
	defer m.registry.endUpdate(s)

	spec.Name = s.base
	if err := spec.Validate(); err != nil {
		return "", err
	}
	// New names first: nothing was touched yet if one is taken.
	added, err := m.registry.extend(s, spec.Expand())
	if err != nil {
		return "", fmt.Errorf("update process %q: %w", s.base, err)
	}
	wanted := slices.DeleteFunc(slices.Clone(old), func(p *member) bool { return !p.wanted() })

	if err = stop(old, wait); err == nil {
		current := m.registry.assign(s, spec)
		if err = m.startAll(current); err == nil {
			surplus := slices.DeleteFunc(old, func(p *member) bool { return slices.Contains(current, p) })
			return s.base, m.remove(surplus, wait)
		}
	}

	failed := fmt.Errorf("update process %q failed: %w", s.base, err)
	rollback := errors.Join(m.remove(added, wait), stop(old, wait))
	m.registry.assign(s, oldSpec)
	rollback = errors.Join(rollback, m.startAll(wanted))
	if rollback != nil {
		return "", fmt.Errorf("%w (rollback failed: %w)", failed, rollback)
	}
	return "", failed
}

// UnregisterInstances removes the complete set that currentName belongs to and
// returns its base name.
func (m *Manager) UnregisterInstances(currentName string, wait time.Duration) (string, error) {
	base, _, members, err := m.registry.setOf(currentName)
	if err != nil {
		return "", err
	}
	if err := m.unregister(members, wait); err != nil {
		return "", err
	}
	return base, nil
}

// UnregisterBases removes the complete sets with these base names, at the same
// time. A name that is not registered is skipped.
func (m *Manager) UnregisterBases(bases []string, wait time.Duration) error {
	var members []*member
	for _, base := range bases {
		if _, _, set, err := m.registry.setOf(base); err == nil {
			members = append(members, set...)
		}
	}
	return m.unregister(members, wait)
}

func (m *Manager) unregister(members []*member, wait time.Duration) error {
	if err := m.registry.removable(members); err != nil {
		return err
	}
	return m.remove(members, wait)
}

// Stop stops a process without unregistering it
func (m *Manager) Stop(name string, wait time.Duration) error {
	p, err := m.registry.process(name)
	if err != nil {
		return err
	}
	return p.Supervisor.Stop(wait)
}

// Unregister stops and removes a process from management. If it cannot be
// stopped it stays registered.
func (m *Manager) Unregister(name string, wait time.Duration) error {
	p, err := m.registry.process(name)
	if err != nil {
		return err
	}
	return m.unregister([]*member{p}, wait)
}

// Status returns status for a single process
func (m *Manager) Status(name string) (process.Status, error) {
	p, err := m.registry.process(name)
	if err != nil {
		return process.Status{}, err
	}
	return p.Status(), nil
}

// LogsSince returns captured stdout/stderr lines for name since the given
// offset, plus the offset to pass as `since` on the next poll.
func (m *Manager) LogsSince(name string, since uint64, limit int) ([]process.LogLine, uint64, error) {
	p, err := m.registry.process(name)
	if err != nil {
		return nil, since, err
	}
	lines, next := p.Supervisor.LogsSince(since, limit)
	return lines, next, nil
}

// StartAll starts the processes that pattern means: a process, all instances of
// a base name, or the matches of a pattern such as web*. An empty pattern means
// all. StopAll, UnregisterAll, StatusAll and Count choose in the same way.
func (m *Manager) StartAll(pattern string) error {
	var errs []error
	for _, p := range m.registry.find(pattern) {
		errs = append(errs, m.start(p))
	}
	return errors.Join(errs...)
}

// StopAll stops the processes that pattern means, at the same time.
func (m *Manager) StopAll(pattern string, wait time.Duration) error {
	return stop(m.registry.find(pattern), wait)
}

// UnregisterAll stops and unregisters the processes that pattern means.
func (m *Manager) UnregisterAll(pattern string, wait time.Duration) error {
	return m.unregister(m.registry.find(pattern), wait)
}

// StatusAll returns the status of the processes that pattern means, sorted by
// name.
func (m *Manager) StatusAll(pattern string) ([]process.Status, error) {
	statuses := make([]process.Status, 0) // never nil
	for _, p := range m.registry.find(pattern) {
		statuses = append(statuses, p.Status())
	}
	return statuses, nil
}

// Count returns how many of the processes that pattern means are running.
func (m *Manager) Count(pattern string) (int, error) {
	count := 0
	for _, p := range m.registry.find(pattern) {
		if p.Status().Running {
			count++
		}
	}
	return count, nil
}

// Shutdown ends all processes at the same time, except detached ones, which
// keep running and can be recovered from their PID files. Nothing can be
// registered or started any more, not even by a call that is going on.
func (m *Manager) Shutdown() error {
	// Stop metrics collection first
	if m.metricsCancel != nil {
		m.metricsCancel()
	}

	m.mu.RLock()
	collector := m.metricsCollector
	m.mu.RUnlock()

	if collector != nil {
		collector.Stop()
	}

	err := forEach(m.registry.close(), func(p *member) error { return p.Supervisor.Shutdown(shutdownWait) })
	m.shared.async.end(shutdownWait)
	m.shared.history.close(historyFlush)
	return err
}

// mergeEnv merges global and process-specific environment variables
func (m *Manager) mergeEnv(spec process.Spec) []string {
	m.mu.RLock()
	envManager := m.envManager
	m.mu.RUnlock()

	return envManager.Merge(spec.Env)
}

// ApplyConfig makes specs the registered processes:
//  1. Processes that are not in specs are stopped and removed.
//  2. A process that still runs according to its PID file is taken over.
//  3. Everything else is started, dependencies first, then in the order of
//     priority and name.
//
// A process that runs already is not restarted; the next Start uses its new
// spec. One process that fails does not keep the others from starting. One that
// could not be examined is not started, as it might run twice.
func (m *Manager) ApplyConfig(specs []process.Spec) error {
	wanted := make(map[string]string) // process name -> base name
	bases := make(map[string]bool)
	for _, spec := range specs {
		if bases[spec.Name] {
			return fmt.Errorf("apply config: duplicate process name %q", spec.Name)
		}
		bases[spec.Name] = true
	}
	for _, spec := range specs {
		for _, one := range spec.Expand() {
			if _, taken := wanted[one.Name]; taken || one.Name != spec.Name && bases[one.Name] {
				return fmt.Errorf("apply config: duplicate process name %q", one.Name)
			}
			wanted[one.Name] = spec.Name
		}
	}

	var surplus []*member
	for _, p := range m.registry.find("") {
		if base, ok := wanted[p.name]; !ok || base != p.set.base {
			surplus = append(surplus, p)
		}
	}
	var errs []error
	if err := m.unregister(surplus, shutdownWait); err != nil {
		errs = append(errs, fmt.Errorf("apply config: %w", err))
	}

	specs = slices.Clone(specs)
	slices.SortFunc(specs, func(a, b process.Spec) int {
		return cmp.Or(cmp.Compare(a.Priority, b.Priority), cmp.Compare(a.Name, b.Name))
	})
	// Register everything before starting anything, so that dependencies may
	// refer to a process further down.
	var members []*member
	for _, spec := range specs {
		s, _, err := m.registry.addOrFind(spec)
		if err == nil {
			_, err = m.registry.extend(s, spec.Expand())
		}
		if err != nil {
			errs = append(errs, fmt.Errorf("apply config %q: %w", spec.Name, err))
			continue
		}
		members = append(members, m.registry.assign(s, spec)...)
	}

	l := &launch{m: m, blocked: make(map[*member]error)}
	for _, p := range members {
		if _, err := m.recover(p); err != nil {
			l.blocked[p] = err
		}
	}
	for _, p := range members {
		if err := l.start(p, nil); err != nil {
			errs = append(errs, fmt.Errorf("apply config %q: %w", p.name, err))
		}
	}
	return errors.Join(errs...)
}

// InstanceGroup defines a group of processes to be managed together
// where each member can have multiple instances (e.g., web-1, web-2, web-3)
type InstanceGroup struct {
	Name    string
	Members []process.Spec
}

// SetInstanceGroups configures the instance group definitions
func (m *Manager) SetInstanceGroups(groups []InstanceGroup) {
	m.mu.Lock()
	defer m.mu.Unlock()

	// Clear existing groups
	m.groups = make(map[string]InstanceGroup)

	// Set new groups
	for _, group := range groups {
		m.groups[group.Name] = group
	}
}

// GetInstanceGroup returns the instance group specification by name
func (m *Manager) GetInstanceGroup(name string) (InstanceGroup, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	group, exists := m.groups[name]
	if !exists {
		return InstanceGroup{}, fmt.Errorf("instance group %s not found", name)
	}
	return group, nil
}

// ListInstanceGroups returns a sorted snapshot that callers can safely inspect.
func (m *Manager) ListInstanceGroups() []InstanceGroup {
	m.mu.RLock()
	defer m.mu.RUnlock()

	groups := make([]InstanceGroup, 0, len(m.groups))
	for _, group := range m.groups {
		copyGroup := InstanceGroup{Name: group.Name, Members: make([]process.Spec, len(group.Members))}
		for i := range group.Members {
			copyGroup.Members[i] = *group.Members[i].DeepCopy()
		}
		groups = append(groups, copyGroup)
	}
	sort.Slice(groups, func(i, j int) bool { return groups[i].Name < groups[j].Name })
	return groups
}

// InstanceGroupStatus returns status of all processes in an instance group
func (m *Manager) InstanceGroupStatus(groupName string) (map[string][]process.Status, error) {
	group, err := m.GetInstanceGroup(groupName)
	if err != nil {
		return nil, err
	}

	result := make(map[string][]process.Status)

	for _, spec := range group.Members {
		result[spec.Name], _ = m.StatusAll(spec.Name)
	}

	return result, nil
}

// InstanceGroupStart starts all processes in an instance group
func (m *Manager) InstanceGroupStart(groupName string) error {
	group, err := m.GetInstanceGroup(groupName)
	if err != nil {
		return err
	}

	var errs []error
	for _, spec := range group.Members {
		members := m.registry.find(spec.Name)
		if len(members) == 0 {
			errs = append(errs, fmt.Errorf("failed to start %s: %w", spec.Name, errNotFound(spec.Name)))
		}
		for _, p := range members {
			if err := m.start(p); err != nil {
				errs = append(errs, fmt.Errorf("failed to start %s: %w", p.name, err))
			}
		}
	}
	return errors.Join(errs...)
}

// InstanceGroupStop stops all processes in an instance group
func (m *Manager) InstanceGroupStop(groupName string, wait time.Duration) error {
	group, err := m.GetInstanceGroup(groupName)
	if err != nil {
		return err
	}

	var errs []error
	for _, spec := range group.Members {
		if err := m.StopAll(spec.Name, wait); err != nil {
			errs = append(errs, fmt.Errorf("failed to stop %s: %w", spec.Name, err))
		}
	}
	return errors.Join(errs...)
}

// GetProcessMetrics returns the latest metrics for a specific process
func (m *Manager) GetProcessMetrics(name string) (stats.ProcessMetrics, bool) {
	m.mu.RLock()
	collector := m.metricsCollector
	m.mu.RUnlock()

	if collector == nil {
		return stats.ProcessMetrics{}, false
	}

	return collector.GetMetrics(name)
}

// GetProcessMetricsHistory returns the historical metrics for a specific process
func (m *Manager) GetProcessMetricsHistory(name string) ([]stats.ProcessMetrics, bool) {
	m.mu.RLock()
	collector := m.metricsCollector
	m.mu.RUnlock()

	if collector == nil {
		return nil, false
	}

	return collector.GetHistory(name)
}

// GetAllProcessMetrics returns the latest metrics for all processes
func (m *Manager) GetAllProcessMetrics() map[string]stats.ProcessMetrics {
	m.mu.RLock()
	collector := m.metricsCollector
	m.mu.RUnlock()

	if collector == nil {
		return make(map[string]stats.ProcessMetrics)
	}

	return collector.GetAllMetrics()
}

// IsProcessMetricsEnabled returns whether process metrics collection is enabled
func (m *Manager) IsProcessMetricsEnabled() bool {
	m.mu.RLock()
	collector := m.metricsCollector
	m.mu.RUnlock()

	return collector != nil && collector.IsEnabled()
}
