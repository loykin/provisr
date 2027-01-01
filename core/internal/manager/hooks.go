package manager

import (
	"context"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/loykin/provisr/core/internal/command"
	"github.com/loykin/provisr/core/internal/instance"
	"github.com/loykin/provisr/core/internal/process"
)

const hookRetryDelay = time.Second

// runHooks runs the hooks of a phase in order, until one fails for good or ctx
// is canceled.
func (s *Supervisor) runHooks(ctx context.Context, spec process.Spec, phase process.LifecyclePhase) error {
	for _, hook := range spec.Lifecycle.GetHooksForPhase(phase) {
		hook.GetDefaults()
		log := slog.With("process", spec.Name, "phase", phase.String(), "hook", hook.Name)

		log.Info("Running hook")
		err := s.runHook(ctx, spec, hook, phase)
		if err != nil && hook.FailureMode == process.FailureModeRetry {
			log.Warn("Hook failed, retrying once", "error", err)
			select {
			case <-time.After(hookRetryDelay):
				err = s.runHook(ctx, spec, hook, phase)
			case <-ctx.Done():
			}
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err != nil {
			if hook.FailureMode != process.FailureModeIgnore {
				return fmt.Errorf("hook %q failed: %w", hook.Name, err)
			}
			log.Warn("Hook failed but continuing due to failure_mode=ignore", "error", err)
		}
	}
	return nil
}

// runHook runs one hook. Like a process it takes its children with it.
func (s *Supervisor) runHook(ctx context.Context, spec process.Spec, hook process.Hook, phase process.LifecyclePhase) error {
	// Its lifetime is that of the instance, not of a context.
	cmd := command.Script(context.Background(), hook.Command)
	cmd.Dir = hook.WorkDir
	if cmd.Dir == "" {
		cmd.Dir = spec.WorkDir
	}
	// The hook sees the environment of its process, overridden by its own.
	env := spec
	env.Env = append([]string(nil), spec.Env...)
	env.Env = append(env.Env, hook.Env...)
	env.Env = append(env.Env,
		"PROVISR_PROCESS_NAME="+spec.Name,
		"PROVISR_HOOK_NAME="+hook.Name,
		"PROVISR_HOOK_PHASE="+phase.String(),
	)
	cmd.Env = s.envMerger(env)

	i, err := instance.Launch(cmd, instance.Options{})
	if err != nil {
		return err
	}
	if hook.RunMode == process.RunModeAsync {
		s.async.watch(func(ctx context.Context) {
			if err := waitHook(ctx, i, hook.Timeout); err != nil {
				slog.Warn("Async hook failed", "process", spec.Name, "hook", hook.Name, "error", err)
			}
		})
		return nil
	}
	return waitHook(ctx, i, hook.Timeout)
}

// asyncHooks looks after the hooks that no start or stop waits for. They may
// outlive their process, as an async post_stop hook has to, but not provisr.
type asyncHooks struct {
	ctx    context.Context
	cancel context.CancelFunc

	mu      sync.Mutex // no hook is added once end waits
	ended   bool
	running sync.WaitGroup
}

func newAsyncHooks() *asyncHooks {
	a := &asyncHooks{}
	a.ctx, a.cancel = context.WithCancel(context.Background())
	return a
}

// watch runs f, which has to end the hook when its context is canceled.
func (a *asyncHooks) watch(f func(context.Context)) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.ended {
		go f(a.ctx)
		return
	}
	a.running.Go(func() { f(a.ctx) })
}

// end lets the hooks finish, and stops those that still run after wait.
func (a *asyncHooks) end(wait time.Duration) {
	a.mu.Lock()
	a.ended = true
	a.mu.Unlock()
	late := time.AfterFunc(wait, a.cancel)
	defer late.Stop()
	a.running.Wait()
	a.cancel()
}

func waitHook(ctx context.Context, i *instance.Instance, timeout time.Duration) error {
	limit := time.NewTimer(timeout)
	defer limit.Stop()
	select {
	case <-i.Done():
		return i.Exit().Err
	case <-limit.C:
		_ = i.Stop(0)
		return fmt.Errorf("timed out after %s", timeout)
	case <-ctx.Done():
		_ = i.Stop(0)
		return ctx.Err()
	}
}
