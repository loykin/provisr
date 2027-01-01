package manager

import (
	"context"
	"fmt"
	"log/slog"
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
		go func() {
			if err := waitHook(context.Background(), i, hook.Timeout); err != nil {
				slog.Warn("Async hook failed", "process", spec.Name, "hook", hook.Name, "error", err)
			}
		}()
		return nil
	}
	return waitHook(ctx, i, hook.Timeout)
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
