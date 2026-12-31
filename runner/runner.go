// Package runner orchestrates a single deploy run. It drives
// the chosen engine through Preflight → Upload → RenderEnv →
// StartProcesses → Caddy → HealthCheck, invokes operator-supplied hooks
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

	"github.com/a-digi/coco-deploy/caddy"
	"github.com/a-digi/coco-deploy/engine"
)

// caddyTransportProvider is an optional capability an Engine can
// implement to support `caddy:` blocks in deploy.yaml — see the
// caddy package. Checked via a type assertion in applyCaddy, the
// same "optional interface" idiom as io.ReaderFrom/io.WriterTo:
// engines that don't implement it simply can't be combined with a
// caddy: block, and Deploy reports that clearly rather than silently
// ignoring the declared blocks.
type caddyTransportProvider interface {
	CaddyTransport() (caddy.Transport, error)
}

// connector is an optional capability: an Engine that can connect to its
// host without changing anything there. `caddy_server:` needs it.
type connector interface {
	Connect(ctx context.Context) error
}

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

	if err := r.ensureCaddyServer(ctx, rel, log); err != nil {
		return fmt.Errorf("caddy_server: %w", err)
	}

	log.Infof("[deploy] preflight")
	if err := r.Engine.Preflight(ctx, rel); err != nil {
		return fmt.Errorf("preflight: %w", err)
	}

	caddyErr, err := r.runDeployPhases(ctx, rel, log)
	if err != nil {
		return r.handlePhaseFailure(ctx, rel, log, err)
	}
	// The release itself is healthy, so a failed Caddy step is reported
	// (the CLI exits non-zero) but does not roll the release back.
	if caddyErr != nil {
		return caddyErr
	}

	if err := runHooks(ctx, execHook, log, "post_deploy", rel.Hooks.PostDeploy); err != nil {
		return fmt.Errorf("post_deploy hook: %w", err)
	}

	log.Infof("[deploy] done")
	return nil
}

// ensureCaddyServer runs before Preflight, so that a host with an
// unsuitable Caddy is left exactly as it is.
func (r *Runner) ensureCaddyServer(ctx context.Context, rel engine.Release, log Logger) error {
	if rel.CaddyServer == nil {
		return nil
	}
	host, canConnect := r.Engine.(connector)
	provider, hasTransport := r.Engine.(caddyTransportProvider)
	if !canConnect || !hasTransport {
		return fmt.Errorf("engine %q cannot check or install Caddy", r.Engine.Name())
	}
	log.Infof("[deploy] check Caddy (%s)", rel.CaddyServer.Version)
	if err := host.Connect(ctx); err != nil {
		return err
	}
	transport, err := provider.CaddyTransport()
	if err != nil {
		return err
	}
	return caddy.EnsureServer(ctx, transport, *rel.CaddyServer, func(message string) {
		log.Infof("[deploy] caddy: %s", message)
	})
}

// runDeployPhases returns a failed Caddy step separately from the
// failures that need a rollback.
func (r *Runner) runDeployPhases(ctx context.Context, rel engine.Release, log Logger) (caddyErr, err error) {
	log.Infof("[deploy] upload artifacts (%d)", len(rel.Artifacts))
	if err := r.Engine.UploadArtifacts(ctx, rel); err != nil {
		return nil, fmt.Errorf("upload artifacts: %w", err)
	}
	log.Infof("[deploy] render env (%d vars)", len(rel.Env))
	if err := r.Engine.RenderEnv(ctx, rel); err != nil {
		return nil, fmt.Errorf("render env: %w", err)
	}
	log.Infof("[deploy] start processes (%d)", len(rel.Processes))
	if err := r.Engine.StartProcesses(ctx, rel); err != nil {
		return nil, fmt.Errorf("start processes: %w", err)
	}

	// Caddy comes before the health check: the checked address often
	// exists only once its entry is there. The check runs even after a
	// failed Caddy step, because it decides whether the release stays.
	applied, caddyErr := r.applyCaddy(ctx, rel, log)
	if caddyErr != nil {
		log.Errorf("[deploy] caddy: %v", caddyErr)
		caddyErr = fmt.Errorf("caddy: %w", caddyErr)
	}

	if rel.HealthCheck.URL == "" {
		return caddyErr, nil
	}
	log.Infof("[deploy] health check %s", rel.HealthCheck.URL)
	if err := r.Engine.HealthCheck(ctx, rel); err != nil {
		r.undoCaddy(ctx, applied, log)
		return caddyErr, errors.Join(fmt.Errorf("health check: %w", err), caddyErr)
	}
	return caddyErr, nil
}

// undoCaddy brings the previous Caddy entries back, so that they fit
// the previous release again. It works even if ctx was cancelled.
func (r *Runner) undoCaddy(ctx context.Context, applied *caddy.Applied, log Logger) {
	if applied == nil || r.Options.NoRollback {
		return
	}
	if err := applied.Undo(context.WithoutCancel(ctx)); err != nil {
		log.Errorf("[deploy] caddy: going back failed: %v", err)
		return
	}
	log.Infof("[deploy] caddy: previous entries are in place")
}

// applyCaddy is a no-op when rel.Caddy is empty — every existing
// deploy.yaml without a caddy: block sees zero behavior change. When
// non-empty, it requires the engine to implement
// caddyTransportProvider; an engine that doesn't is a clear
// configuration error (declaring caddy: with an engine that can't
// honor it), not a silent skip.
func (r *Runner) applyCaddy(ctx context.Context, rel engine.Release, log Logger) (*caddy.Applied, error) {
	if len(rel.Caddy) == 0 {
		return nil, nil
	}
	provider, ok := r.Engine.(caddyTransportProvider)
	if !ok {
		return nil, fmt.Errorf("engine %q does not support managing Caddy config, but deploy.yaml declares %d caddy: block(s)", r.Engine.Name(), len(rel.Caddy))
	}
	transport, err := provider.CaddyTransport()
	if err != nil {
		return nil, fmt.Errorf("get transport: %w", err)
	}
	log.Infof("[deploy] caddy (%d block(s))", len(rel.Caddy))
	return (&caddy.Manager{}).Apply(ctx, transport, rel.Caddy)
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
