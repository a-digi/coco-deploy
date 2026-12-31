package ssh

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path"
	"sort"
	"strings"
	"time"

	"github.com/a-digi/coco-deploy/caddy"
	"github.com/a-digi/coco-deploy/engine"
)

// Engine deploys releases over SSH + SFTP.
type Engine struct {
	cfg         *Config
	paths       paths
	client      *Client
	prevRelease string
}

// New constructs an Engine from a parsed Config.
func New(cfg *Config) *Engine {
	return &Engine{
		cfg:   cfg,
		paths: newPaths(cfg.TargetDir),
	}
}

func (e *Engine) Name() string { return "ssh" }

func (e *Engine) ensureClient(ctx context.Context) error {
	if e.client != nil {
		return nil
	}
	c, err := Dial(ctx, e.cfg)
	if err != nil {
		return err
	}
	e.client = c
	return nil
}

// Connect opens the connection before Preflight, so that the runner can
// check the host before anything is changed there.
func (e *Engine) Connect(ctx context.Context) error {
	return e.ensureClient(ctx)
}

// CaddyTransport implements the runner's optional Caddy-management
// capability by handing back the same live *Client the deploy itself
// is already using — no second connection, no re-parsing the ssh:
// config block independently. Returns an error if called before
// Connect or Preflight has established a connection.
func (e *Engine) CaddyTransport() (caddy.Transport, error) {
	if e.client == nil {
		return nil, fmt.Errorf("ssh: engine not connected yet (CaddyTransport called before Preflight)")
	}
	return e.client, nil
}

func (e *Engine) Close() error {
	if e.client == nil {
		return nil
	}
	err := e.client.Close()
	e.client = nil
	return err
}

func (e *Engine) Preflight(ctx context.Context, rel engine.Release) error {
	if err := e.ensureClient(ctx); err != nil {
		return err
	}
	for _, a := range rel.Artifacts {
		switch a.Kind {
		case engine.KindBinary, engine.KindDirectory, engine.KindArchive:
		case engine.KindImage:
			return fmt.Errorf("ssh engine: image artifacts are not supported (artifact %q)", a.Name)
		default:
			return fmt.Errorf("ssh engine: unknown artifact kind %q (artifact %q)", a.Kind, a.Name)
		}
	}
	for _, p := range rel.Processes {
		if p.Restart == engine.RestartRolling {
			return fmt.Errorf("ssh engine: rolling restart not supported on single-host target (process %q)", p.Name)
		}
	}
	bootstrap := []string{e.paths.base}
	if e.cfg.Layout != LayoutFlat {
		bootstrap = append(bootstrap, e.paths.releases, e.paths.shared)
	}
	for _, d := range bootstrap {
		if err := e.client.MkdirAll(ctx, d); err != nil {
			return fmt.Errorf("ssh engine: mkdir %s: %w", d, err)
		}
	}
	if err := e.runRemoteHooks(ctx, "pre_deploy", rel.RemoteHooks.PreDeploy); err != nil {
		return err
	}
	return nil
}

func (e *Engine) UploadArtifacts(ctx context.Context, rel engine.Release) error {
	if err := e.ensureClient(ctx); err != nil {
		return err
	}
	flat := e.cfg.Layout == LayoutFlat
	if !flat {
		relDir := e.paths.releaseDir(rel.VersionStamp)
		if err := e.client.MkdirAll(ctx, relDir); err != nil {
			return fmt.Errorf("ssh engine: mkdir release dir %s: %w", relDir, err)
		}
	}
	for _, a := range rel.Artifacts {
		var remote string
		if flat {
			remote = e.paths.flatArtifactPath(a.Target)
		} else {
			remote = e.paths.artifactPath(rel.VersionStamp, a.Target)
		}
		switch a.Kind {
		case engine.KindBinary, engine.KindArchive:
			if err := e.clearIfTypeMismatch(ctx, remote, false); err != nil {
				return fmt.Errorf("artifact %q: %w", a.Name, err)
			}
			if a.Kind == engine.KindBinary && a.PreDeploy != "" {
				if _, err := e.client.Run(ctx, a.PreDeploy); err != nil {
					return fmt.Errorf("artifact %q pre_deploy: %w", a.Name, err)
				}
				if _, err := e.client.Run(ctx, fmt.Sprintf("rm -f %s", shellQuote(remote))); err != nil {
					return fmt.Errorf("artifact %q: remove old binary: %w", a.Name, err)
				}
			}
			mode := a.Mode
			if mode == 0 {
				mode = 0o644
			}
			if err := e.client.UploadFile(ctx, a.Source, remote, mode); err != nil {
				return fmt.Errorf("artifact %q: %w", a.Name, err)
			}
			if a.PostDeploy != "" {
				if _, err := e.client.Run(ctx, a.PostDeploy); err != nil {
					return fmt.Errorf("artifact %q post_deploy: %w", a.Name, err)
				}
			}
		case engine.KindDirectory:
			if err := e.clearIfTypeMismatch(ctx, remote, true); err != nil {
				return fmt.Errorf("artifact %q: %w", a.Name, err)
			}
			if err := e.client.UploadDir(ctx, a.Source, remote); err != nil {
				return fmt.Errorf("artifact %q: %w", a.Name, err)
			}
		default:
			return fmt.Errorf("artifact %q: unsupported kind %q", a.Name, a.Kind)
		}
	}
	return nil
}

func (e *Engine) runRemoteHooks(ctx context.Context, label string, cmds []string) error {
	for i, cmd := range cmds {
		cmd = strings.TrimSpace(cmd)
		if cmd == "" {
			continue
		}
		if _, err := e.client.Run(ctx, cmd); err != nil {
			return fmt.Errorf("ssh engine: remote %s hook[%d] %q: %w", label, i, cmd, err)
		}
	}
	return nil
}

func (e *Engine) clearIfTypeMismatch(ctx context.Context, remote string, wantDir bool) error {
	fi, err := e.client.Stat(remote)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return fmt.Errorf("stat %s: %w", remote, err)
	}
	if fi.IsDir() == wantDir {
		return nil
	}
	if err := e.guardEngineManaged(remote); err != nil {
		return err
	}
	var rmCmd string
	if fi.IsDir() {
		rmCmd = fmt.Sprintf("rm -rf %s", shellQuote(remote))
	} else {
		rmCmd = fmt.Sprintf("rm -f %s", shellQuote(remote))
	}
	_, err = e.client.Run(ctx, rmCmd)
	return err
}

func (e *Engine) guardEngineManaged(remote string) error {
	clean := path.Clean(remote)
	managed := []string{e.paths.base}
	if e.cfg.Layout != LayoutFlat {
		managed = append(managed, e.paths.releases, e.paths.current, e.paths.shared)
	}
	for _, m := range managed {
		if clean == m {
			return fmt.Errorf("refusing to delete %q — collides with engine-managed path; pick a different target or change target_dir", clean)
		}
	}
	return nil
}

func (e *Engine) RenderEnv(ctx context.Context, rel engine.Release) error {
	if len(rel.Env) == 0 {
		return nil
	}
	if err := e.ensureClient(ctx); err != nil {
		return err
	}
	buf := renderEnvFile(rel.Env)
	if e.cfg.Layout == LayoutFlat {
		if err := e.client.MkdirAll(ctx, e.paths.base); err != nil {
			return err
		}
		return e.client.WriteFile(ctx, e.paths.flatEnvFile(), buf, 0o600)
	}
	if err := e.client.MkdirAll(ctx, e.paths.shared); err != nil {
		return err
	}
	return e.client.WriteFile(ctx, e.paths.envFile(), buf, 0o600)
}

func renderEnvFile(env map[string]string) []byte {
	keys := make([]string, 0, len(env))
	for k := range env {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var sb strings.Builder
	for _, k := range keys {
		sb.WriteString(k)
		sb.WriteString("=")
		sb.WriteString(shellQuote(env[k]))
		sb.WriteString("\n")
	}
	return []byte(sb.String())
}

func (e *Engine) StartProcesses(ctx context.Context, rel engine.Release) error {
	if err := e.ensureClient(ctx); err != nil {
		return err
	}
	if e.cfg.Layout != LayoutFlat {
		e.prevRelease = e.client.ReadlinkSafe(e.paths.current)
		if err := e.rememberPreviousRelease(ctx, rel.VersionStamp); err != nil {
			return fmt.Errorf("remember previous release: %w", err)
		}
		target := e.paths.releaseDir(rel.VersionStamp)
		if err := e.client.Symlink(ctx, target, e.paths.current); err != nil {
			return fmt.Errorf("symlink current: %w", err)
		}
	}
	for _, p := range rel.Processes {
		if err := e.restartUnit(ctx, p); err != nil {
			return err
		}
	}
	if err := e.runRemoteHooks(ctx, "post_deploy", rel.RemoteHooks.PostDeploy); err != nil {
		return err
	}
	return nil
}

func (e *Engine) restartUnit(ctx context.Context, p engine.Process) error {
	unit := p.Name
	cmd := fmt.Sprintf("systemctl restart %s", shellQuote(unit))
	if p.Restart == engine.RestartReload {
		cmd = fmt.Sprintf("systemctl reload %s", shellQuote(unit))
	}
	if _, err := e.client.Run(ctx, cmd); err != nil {
		return fmt.Errorf("process %q: %w", p.Name, err)
	}
	return nil
}

func (e *Engine) HealthCheck(ctx context.Context, rel engine.Release) error {
	hc := rel.HealthCheck
	if hc.URL == "" {
		return nil
	}
	expect := hc.ExpectStatus
	if expect == 0 {
		expect = 200
	}
	timeout := time.Duration(hc.TimeoutMS) * time.Millisecond
	if timeout <= 0 {
		timeout = 60 * time.Second
	}
	interval := time.Duration(hc.IntervalMS) * time.Millisecond
	if interval < 500*time.Millisecond {
		interval = 2 * time.Second
	}
	deadline := time.Now().Add(timeout)

	httpClient := &http.Client{Timeout: 5 * time.Second}
	var lastErr error
	for time.Now().Before(deadline) {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, hc.URL, nil)
		if err != nil {
			return err
		}
		resp, err := httpClient.Do(req)
		if err == nil {
			_, _ = io.Copy(io.Discard, resp.Body)
			_ = resp.Body.Close()
			if resp.StatusCode == expect {
				return nil
			}
			lastErr = fmt.Errorf("unexpected status %d (want %d)", resp.StatusCode, expect)
		} else {
			lastErr = err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(interval):
		}
	}
	if lastErr == nil {
		lastErr = errors.New("health check timed out")
	}
	return lastErr
}

func (e *Engine) Rollback(ctx context.Context, rel engine.Release) error {
	if e.cfg.Layout == LayoutFlat {
		return engine.ErrRollbackUnsupported
	}
	if err := e.ensureClient(ctx); err != nil {
		return err
	}
	if e.prevRelease == "" {
		return engine.ErrRollbackUnsupported
	}
	return e.switchTo(ctx, e.prevRelease, rel)
}

func (e *Engine) Status(ctx context.Context) (engine.StatusReport, error) {
	if err := e.ensureClient(ctx); err != nil {
		return engine.StatusReport{}, err
	}
	report := engine.StatusReport{
		Engine: "ssh",
		Target: e.cfg.Host,
		Notes:  map[string]string{},
	}
	currentTarget := e.client.ReadlinkSafe(e.paths.current)
	if currentTarget != "" {
		report.CurrentVersion = path.Base(currentTarget)
	}
	if report.CurrentVersion != "" {
		if previous, err := e.previousRelease(ctx, report.CurrentVersion); err == nil {
			report.PreviousVersion = previous
		}
	}
	report.Notes["target_dir"] = e.paths.base
	return report, nil
}

// PruneOldReleases is called after a successful deploy. Never fails
// the deploy — surface errors as warnings.
func (e *Engine) PruneOldReleases(ctx context.Context) error {
	if e.cfg.KeepReleases <= 0 {
		return nil
	}
	if err := e.ensureClient(ctx); err != nil {
		return err
	}
	entries, err := e.client.ListDir(e.paths.releases)
	if err != nil {
		return err
	}
	if len(entries) <= e.cfg.KeepReleases {
		return nil
	}
	sort.Sort(sort.Reverse(sort.StringSlice(entries)))
	toDelete := entries[e.cfg.KeepReleases:]
	current := path.Base(e.client.ReadlinkSafe(e.paths.current))
	// Several failed deploys must not push out the release to go back to.
	previous, err := e.previousRelease(ctx, current)
	if err != nil {
		previous = "" // its folder is gone, so there is nothing to protect
	}
	for _, name := range toDelete {
		if name == current || name == previous {
			continue
		}
		dir := e.paths.releaseDir(name)
		if _, err := e.client.Run(ctx, fmt.Sprintf("rm -rf %s", shellQuote(dir))); err != nil {
			return fmt.Errorf("prune %s: %w", name, err)
		}
	}
	return nil
}
