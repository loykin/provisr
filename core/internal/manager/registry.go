package manager

import (
	"cmp"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"

	"github.com/loykin/provisr/core/internal/process"
)

// registry knows which processes there are and which of them belong together.
// Whether a process runs is not recorded here; its Supervisor knows.
//
// The lock protects the maps and the fields of set and member. It is never held
// while a process is started or stopped.
type registry struct {
	newSupervisor func(process.Spec) *Supervisor

	mu        sync.RWMutex
	sets      map[string]*set    // by base name: web
	processes map[string]*member // by process name: web-1
	closed    bool               // nothing is added any more
}

// set is what was registered with one spec: a process, or all its instances.
type set struct {
	base     string
	spec     process.Spec // as the user wrote it, before Expand
	members  []*member
	updating bool // one update at a time, and no removal meanwhile
}

type member struct {
	*Supervisor
	name string
	set  *set
	spec process.Spec // its part of set.spec, used by the next start
}

func newRegistry(newSupervisor func(process.Spec) *Supervisor) *registry {
	return &registry{
		newSupervisor: newSupervisor,
		sets:          make(map[string]*set),
		processes:     make(map[string]*member),
	}
}

// add registers a new set. Either all of its names are free or nothing happens.
func (r *registry) add(spec process.Spec) (*set, []*member, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.sets[spec.Name] != nil {
		return nil, nil, errRegistered(spec.Name)
	}
	return r.addLocked(spec)
}

// addOrFind is add, but a set that is already registered is returned as it is.
func (r *registry) addOrFind(spec process.Spec) (*set, []*member, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if s := r.sets[spec.Name]; s != nil {
		if s.updating {
			return nil, nil, errUpdating(s.base)
		}
		return s, slices.Clone(s.members), nil
	}
	return r.addLocked(spec)
}

func (r *registry) addLocked(spec process.Spec) (*set, []*member, error) {
	s := &set{base: spec.Name, spec: *spec.DeepCopy()}
	added, err := r.extendLocked(s, spec.Expand())
	if err != nil {
		return nil, nil, err
	}
	r.sets[s.base] = s
	return s, added, nil
}

// extend registers those of specs that s does not have yet.
func (r *registry) extend(s *set, specs []process.Spec) ([]*member, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.sets[s.base] != s {
		return nil, errNotFound(s.base)
	}
	return r.extendLocked(s, specs)
}

func (r *registry) extendLocked(s *set, specs []process.Spec) ([]*member, error) {
	if r.closed {
		return nil, errShutdown
	}
	// A name means either one process or one set.
	if m := r.processes[s.base]; m != nil && m.set != s {
		return nil, errRegistered(s.base)
	}
	var missing []process.Spec
	for _, spec := range specs {
		m, other := r.processes[spec.Name], r.sets[spec.Name]
		if m != nil && m.set != s || other != nil && other != s {
			return nil, errRegistered(spec.Name)
		}
		if m == nil {
			missing = append(missing, spec)
		}
	}
	added := make([]*member, 0, len(missing))
	for _, spec := range missing {
		m := &member{Supervisor: r.newSupervisor(spec), name: spec.Name, set: s, spec: spec}
		r.processes[m.name] = m
		added = append(added, m)
	}
	s.members = append(s.members, added...)
	return added, nil
}

// close refuses new processes from now on and returns those there are.
func (r *registry) close() []*member {
	r.mu.Lock()
	r.closed = true
	r.mu.Unlock()
	return r.find("")
}

// assign makes spec the spec of s and returns the members it describes.
func (r *registry) assign(s *set, spec process.Spec) []*member {
	r.mu.Lock()
	defer r.mu.Unlock()
	s.spec = *spec.DeepCopy()
	var members []*member
	for _, one := range spec.Expand() {
		if m := r.processes[one.Name]; m != nil && m.set == s {
			m.spec = one
			members = append(members, m)
		}
	}
	return members
}

// drop forgets a member. The last one takes its set along.
func (r *registry) drop(m *member) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.processes[m.name] != m {
		return
	}
	delete(r.processes, m.name)
	s := m.set
	s.members = slices.DeleteFunc(s.members, func(o *member) bool { return o == m })
	if len(s.members) == 0 && r.sets[s.base] == s {
		delete(r.sets, s.base)
	}
}

// beginUpdate reserves the set that name belongs to, until endUpdate.
func (r *registry) beginUpdate(name string) (*set, process.Spec, []*member, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	s := r.setOfLocked(name)
	if s == nil {
		return nil, process.Spec{}, nil, errNotFound(name)
	}
	if s.updating {
		return nil, process.Spec{}, nil, errUpdating(s.base)
	}
	s.updating = true
	return s, *s.spec.DeepCopy(), slices.Clone(s.members), nil
}

func (r *registry) endUpdate(s *set) {
	r.mu.Lock()
	defer r.mu.Unlock()
	s.updating = false
}

// removable fails if one of members belongs to a set that is being updated.
func (r *registry) removable(members []*member) error {
	r.mu.RLock()
	defer r.mu.RUnlock()
	for _, m := range members {
		if m.set.updating {
			return errUpdating(m.set.base)
		}
	}
	return nil
}

// process finds one process by its exact name.
func (r *registry) process(name string) (*member, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	if m := r.processes[name]; m != nil {
		return m, nil
	}
	return nil, errNotFound(name)
}

// setOf finds a set by its base name or by the name of a member. It returns the
// base name, the spec as registered, and the members.
func (r *registry) setOf(name string) (string, process.Spec, []*member, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	s := r.setOfLocked(name)
	if s == nil {
		return "", process.Spec{}, nil, errNotFound(name)
	}
	return s.base, *s.spec.DeepCopy(), slices.Clone(s.members), nil
}

func (r *registry) setOfLocked(name string) *set {
	if m := r.processes[name]; m != nil {
		return m.set
	}
	return r.sets[name]
}

// bases returns the base names of the sets that the processes meant by pattern
// belong to, sorted.
func (r *registry) bases(pattern string) []string {
	var bases []string
	for _, m := range r.find(pattern) {
		bases = append(bases, m.set.base)
	}
	slices.Sort(bases)
	return slices.Compact(bases)
}

func (r *registry) specOf(m *member) process.Spec {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return *m.spec.DeepCopy()
}

// find returns the processes that pattern means, sorted by name: one process,
// the instances of a base name, or whatever matches a pattern with an asterisk
// at its start or end. An empty pattern means all.
func (r *registry) find(pattern string) []*member {
	r.mu.RLock()
	defer r.mu.RUnlock()
	var found []*member
	switch {
	case pattern == "" || strings.Contains(pattern, "*"):
		for name, m := range r.processes {
			if matches(name, pattern) {
				found = append(found, m)
			}
		}
	case r.processes[pattern] != nil:
		found = []*member{r.processes[pattern]}
	case r.sets[pattern] != nil:
		found = slices.Clone(r.sets[pattern].members)
	}
	slices.SortFunc(found, func(a, b *member) int { return cmp.Compare(a.name, b.name) })
	return found
}

// matches supports web*, *web and *web*.
func matches(name, pattern string) bool {
	inner := strings.Trim(pattern, "*")
	before, after := strings.HasPrefix(pattern, "*"), strings.HasSuffix(pattern, "*")
	switch {
	case inner == "":
		return true
	case before && after:
		return strings.Contains(name, inner)
	case after:
		return strings.HasPrefix(name, inner)
	case before:
		return strings.HasSuffix(name, inner)
	default:
		return name == pattern
	}
}

var errShutdown = errors.New("process manager is shut down")

func errNotFound(name string) error   { return fmt.Errorf("process %s not found", name) }
func errRegistered(name string) error { return fmt.Errorf("process %q is already registered", name) }
func errUpdating(base string) error   { return fmt.Errorf("process %q is being updated", base) }
