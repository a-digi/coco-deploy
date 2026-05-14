// Package runner orchestrates a single deploy run. It drives
// the chosen engine through Preflight → Upload → RenderEnv →
// StartProcesses → HealthCheck, invokes operator-supplied hooks
// at the right moments, and triggers Engine.Rollback on failure
// unless the operator disabled it.
//
// The runner itself is engine-agnostic — every behaviour that
// differs per target lives behind the engine.Engine interface.
// New engines require zero runner changes.
package runner

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"

	"github.com/a-digi/coco-deploy/engine"
)

// Logger is the minimum logging contract the runner uses.
type Logger interface {
	Infof(format string, args ...any)
	Errorf(format string, args ...any)
}

// Options tune runner behaviour without adding new function parameters.
type Options struct {
	NoRollback bool
}

// Runner binds an engine + logger + options + hook executor.
// Construct one per deploy invocation.
type Runner struct {
	Engine   engine.Engine
	Log      Logger
	Options  Options
	ExecHook func(ctx context.Context, cmd string) error
}

// Deploy runs the full lifecycle.
func (r *Runner) Deploy(ctx context.Context, rel engine.Release) error {
	execHook := r.execOrDefault()
	log := r.logOrDefault()

	log.Infof("[deploy] engine=%s release=%s version=%s stamp=%s",
		r.Engine.Name(), rel.Name, rel.Version, rel.VersionStamp)

	if err := runHooks(ctx, execHook, log, "pre_deploy", rel.Hooks.PreDeploy); err != nil {
		return fmt.Errorf("pre_deploy hook: %w", err)
	}

	log.Infof("[deploy] preflight")
	if err := r.Engine.Preflight(ctx, rel); err != nil {
		return fmt.Errorf("preflight: %w", err)
	}

	if err := r.runDeployPhases(ctx, rel, log); err != nil {
		return r.handlePhaseFailure(ctx, rel, log, err)
	}

	if err := runHooks(ctx, execHook, log, "post_deploy", rel.Hooks.PostDeploy); err != nil {
		return fmt.Errorf("post_deploy hook: %w", err)
	}

	log.Infof("[deploy] done")
	return nil
}

func (r *Runner) runDeployPhases(ctx context.Context, rel engine.Release, log Logger) error {
	log.Infof("[deploy] upload artifacts (%d)", len(rel.Artifacts))
	if err := r.Engine.UploadArtifacts(ctx, rel); err != nil {
		return fmt.Errorf("upload artifacts: %w", err)
	}
	log.Infof("[deploy] render env (%d vars)", len(rel.Env))
	if err := r.Engine.RenderEnv(ctx, rel); err != nil {
		return fmt.Errorf("render env: %w", err)
	}
	log.Infof("[deploy] start processes (%d)", len(rel.Processes))
	if err := r.Engine.StartProcesses(ctx, rel); err != nil {
		return fmt.Errorf("start processes: %w", err)
	}
	if rel.HealthCheck.URL == "" {
		return nil
	}
	log.Infof("[deploy] health check %s", rel.HealthCheck.URL)
	if err := r.Engine.HealthCheck(ctx, rel); err != nil {
		return fmt.Errorf("health check: %w", err)
	}
	return nil
}

func (r *Runner) handlePhaseFailure(ctx context.Context, rel engine.Release, log Logger, phaseErr error) error {
	if r.Options.NoRollback {
		log.Errorf("[deploy] failure (rollback disabled): %v", phaseErr)
		return phaseErr
	}
	log.Errorf("[deploy] failure, rolling back: %v", phaseErr)
	rbErr := r.Engine.Rollback(ctx, rel)
	if rbErr == nil {
		log.Infof("[deploy] rollback complete")
		return phaseErr
	}
	if errors.Is(rbErr, engine.ErrRollbackUnsupported) {
		log.Errorf("[deploy] engine does not support rollback: %v", rbErr)
		return phaseErr
	}
	log.Errorf("[deploy] rollback failed: %v", rbErr)
	return fmt.Errorf("%w (rollback also failed: %v)", phaseErr, rbErr)
}

func runHooks(ctx context.Context, execHook func(context.Context, string) error, log Logger, label string, cmds []string) error {
	if len(cmds) == 0 {
		return nil
	}
	log.Infof("[deploy] %s hooks (%d)", label, len(cmds))
	for i, cmd := range cmds {
		cmd = strings.TrimSpace(cmd)
		if cmd == "" {
			continue
		}
		log.Infof("[deploy] %s[%d] $ %s", label, i, cmd)
		if err := execHook(ctx, cmd); err != nil {
			return fmt.Errorf("command %d %q: %w", i, cmd, err)
		}
	}
	return nil
}

func (r *Runner) execOrDefault() func(context.Context, string) error {
	if r.ExecHook != nil {
		return r.ExecHook
	}
	return ExecShell
}

func (r *Runner) logOrDefault() Logger {
	if r.Log != nil {
		return r.Log
	}
	return noopLogger{}
}

// ExecShell is the default hook executor. It runs the command
// line via /bin/sh -c.
func ExecShell(ctx context.Context, cmd string) error {
	c := exec.CommandContext(ctx, "/bin/sh", "-c", cmd)
	c.Stdout = newPrefixWriter(os.Stdout, "  ")
	c.Stderr = newPrefixWriter(os.Stderr, "  ")
	return c.Run()
}

type prefixWriter struct {
	w       io.Writer
	prefix  string
	atStart bool
}

func newPrefixWriter(w io.Writer, prefix string) *prefixWriter {
	return &prefixWriter{w: w, prefix: prefix, atStart: true}
}

func (p *prefixWriter) Write(b []byte) (int, error) {
	total := 0
	for len(b) > 0 {
		if p.atStart {
			if _, err := io.WriteString(p.w, p.prefix); err != nil {
				return total, err
			}
			p.atStart = false
		}
		nl := bytes.IndexByte(b, '\n')
		if nl < 0 {
			n, err := p.w.Write(b)
			total += n
			return total, err
		}
		n, err := p.w.Write(b[:nl+1])
		total += n
		if err != nil {
			return total, err
		}
		b = b[nl+1:]
		p.atStart = true
	}
	return total, nil
}

type noopLogger struct{}

func (noopLogger) Infof(string, ...any)  {}
func (noopLogger) Errorf(string, ...any) {}
