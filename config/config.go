// Package config parses the deploy YAML and produces a fully-
// resolved engine.Release ready for the runner.
//
// The on-disk YAML carries:
//   - one `engine: <name>` discriminator
//   - one engine-specific block named after the discriminator
//   - common sections (release, artifacts, processes, env,
//     hooks, health_check) that are engine-neutral
//
// Load returns the common sections decoded into typed Go
// structs PLUS the raw `*yaml.Node` for the engine block so
// the engine factory can decode it into its own typed config.
package config

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"gopkg.in/yaml.v3"

	"github.com/a-digi/coco-deploy/caddy"
	"github.com/a-digi/coco-deploy/engine"
	"github.com/a-digi/coco-deploy/secrets"
)

// File is the parsed YAML, ready to be turned into a Release via Build.
type File struct {
	EngineName  string
	EngineBlock *yaml.Node
	Release     ReleaseSpec
	Artifacts   []ArtifactSpec
	Processes   []ProcessSpec
	Env         map[string]string
	HealthCheck HealthCheckSpec
	Hooks       HooksSpec
	RemoteHooks HooksSpec
	// Caddy lists zero or more managed Caddy config blocks to ensure
	// exist on a remote host — see the caddy package's own doc
	// comment and plan/coco-deploy-caddy-driver/plan.md. Optional;
	// most deploy.yaml files won't have one.
	Caddy []caddy.Spec
	// CaddyServer names the Caddy version the host needs. Optional;
	// nil means that the installed Caddy is not looked at.
	CaddyServer *caddy.ServerSpec
	BaseDir     string
}

// ReleaseSpec mirrors the YAML `release:` block.
type ReleaseSpec struct {
	Name    string `yaml:"name"`
	Version string `yaml:"version"`
}

// ArtifactSpec mirrors one entry of the YAML `artifacts:` list.
type ArtifactSpec struct {
	Name       string `yaml:"name"`
	Type       string `yaml:"type"`
	Source     string `yaml:"source"`
	Target     string `yaml:"target"`
	Mode       string `yaml:"mode,omitempty"`
	PreDeploy  string `yaml:"pre_deploy,omitempty"`
	PostDeploy string `yaml:"post_deploy,omitempty"`
}

// ProcessSpec mirrors one entry of the YAML `processes:` list.
type ProcessSpec struct {
	Name    string `yaml:"name"`
	Restart string `yaml:"restart,omitempty"`
}

// HealthCheckSpec mirrors the YAML `health_check:` block.
type HealthCheckSpec struct {
	URL          string `yaml:"url"`
	ExpectStatus int    `yaml:"expect_status,omitempty"`
	Timeout      string `yaml:"timeout,omitempty"`
	Interval     string `yaml:"interval,omitempty"`
}

// HooksSpec mirrors the YAML `hooks:` and `remote_hooks:` blocks.
type HooksSpec struct {
	PreDeploy  []string `yaml:"pre_deploy,omitempty"`
	PostDeploy []string `yaml:"post_deploy,omitempty"`
}

// Load reads + parses + validates the YAML file at path.
func Load(path string) (*File, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, fmt.Errorf("open config: %w", err)
	}
	defer f.Close()
	return load(f, filepath.Dir(absOrSelf(path)))
}

func load(r io.Reader, baseDir string) (*File, error) {
	var root yaml.Node
	if err := yaml.NewDecoder(r).Decode(&root); err != nil {
		return nil, fmt.Errorf("parse yaml: %w", err)
	}
	doc := mappingNode(&root)
	if doc == nil {
		return nil, errors.New("config: top-level YAML must be a mapping")
	}

	out := &File{BaseDir: baseDir}
	if err := decodeChild(doc, "engine", &out.EngineName); err != nil {
		return nil, err
	}
	if strings.TrimSpace(out.EngineName) == "" {
		return nil, errors.New("config: top-level `engine:` is required")
	}
	if err := decodeChild(doc, "release", &out.Release); err != nil {
		return nil, err
	}
	if err := decodeChild(doc, "artifacts", &out.Artifacts); err != nil {
		return nil, err
	}
	if err := decodeChild(doc, "processes", &out.Processes); err != nil {
		return nil, err
	}
	if err := decodeChild(doc, "env", &out.Env); err != nil {
		return nil, err
	}
	if err := decodeChild(doc, "health_check", &out.HealthCheck); err != nil {
		return nil, err
	}
	if err := decodeChild(doc, "hooks", &out.Hooks); err != nil {
		return nil, err
	}
	if err := decodeChild(doc, "remote_hooks", &out.RemoteHooks); err != nil {
		return nil, err
	}
	if err := decodeChild(doc, "caddy", &out.Caddy); err != nil {
		return nil, err
	}
	if err := decodeChild(doc, "caddy_server", &out.CaddyServer); err != nil {
		return nil, err
	}
	if out.CaddyServer == nil && childNode(doc, "caddy_server") != nil {
		return nil, errors.New("config: caddy_server is empty, it needs a version")
	}
	out.EngineBlock = childNode(doc, out.EngineName)
	if out.EngineBlock == nil {
		return nil, fmt.Errorf("config: engine is %q but no top-level `%s:` block found", out.EngineName, out.EngineName)
	}

	if err := validate(out); err != nil {
		return nil, err
	}
	return out, nil
}

func mappingNode(n *yaml.Node) *yaml.Node {
	if n == nil {
		return nil
	}
	if n.Kind == yaml.DocumentNode && len(n.Content) > 0 {
		n = n.Content[0]
	}
	if n.Kind != yaml.MappingNode {
		return nil
	}
	return n
}

func childNode(mapping *yaml.Node, key string) *yaml.Node {
	if mapping == nil {
		return nil
	}
	for i := 0; i+1 < len(mapping.Content); i += 2 {
		if mapping.Content[i].Value == key {
			return mapping.Content[i+1]
		}
	}
	return nil
}

func decodeChild(mapping *yaml.Node, key string, target any) error {
	child := childNode(mapping, key)
	if child == nil {
		return nil
	}
	if err := child.Decode(target); err != nil {
		return fmt.Errorf("config: decode %q: %w", key, err)
	}
	return nil
}

func validate(f *File) error {
	if strings.TrimSpace(f.Release.Name) == "" {
		return errors.New("config: release.name is required")
	}
	if strings.TrimSpace(f.Release.Version) == "" {
		return errors.New("config: release.version is required")
	}
	if len(f.Artifacts) == 0 {
		return errors.New("config: at least one artifact is required")
	}
	seenArtifacts := map[string]struct{}{}
	for i, a := range f.Artifacts {
		if a.Name == "" {
			return fmt.Errorf("config: artifacts[%d].name is required", i)
		}
		if _, dup := seenArtifacts[a.Name]; dup {
			return fmt.Errorf("config: duplicate artifact name %q", a.Name)
		}
		seenArtifacts[a.Name] = struct{}{}
		if !validKind(a.Type) {
			return fmt.Errorf("config: artifacts[%d].type %q must be one of binary|directory|archive|image", i, a.Type)
		}
		if a.Source == "" {
			return fmt.Errorf("config: artifacts[%d].source is required", i)
		}
		if a.Target == "" {
			return fmt.Errorf("config: artifacts[%d].target is required", i)
		}
	}
	seenProcs := map[string]struct{}{}
	for i, p := range f.Processes {
		if p.Name == "" {
			return fmt.Errorf("config: processes[%d].name is required", i)
		}
		if _, dup := seenProcs[p.Name]; dup {
			return fmt.Errorf("config: duplicate process name %q", p.Name)
		}
		seenProcs[p.Name] = struct{}{}
	}
	if f.HealthCheck.URL != "" {
		if !strings.HasPrefix(f.HealthCheck.URL, "http://") && !strings.HasPrefix(f.HealthCheck.URL, "https://") {
			return fmt.Errorf("config: health_check.url must be http(s)")
		}
	}
	if f.CaddyServer != nil {
		if err := f.CaddyServer.Validate(); err != nil {
			return fmt.Errorf("config: caddy_server: %w", err)
		}
	}
	seenCaddyBlockIDs := map[string]struct{}{}
	for i := range f.Caddy {
		// Validate takes a pointer receiver and defaults ReloadCommand
		// in place — indexing f.Caddy directly (not ranging by value)
		// so that default actually persists onto f.Caddy[i].
		if err := f.Caddy[i].Validate(); err != nil {
			return fmt.Errorf("config: caddy[%d]: %w", i, err)
		}
		if _, dup := seenCaddyBlockIDs[f.Caddy[i].BlockID]; dup {
			return fmt.Errorf("config: duplicate caddy block_id %q", f.Caddy[i].BlockID)
		}
		seenCaddyBlockIDs[f.Caddy[i].BlockID] = struct{}{}
	}
	return nil
}

// Build resolves the engine + secrets into a ready-to-run engine.Release.
func (f *File) Build(versionStamp string) (engine.Engine, engine.Release, error) {
	resolver := &secrets.Resolver{BaseDir: f.BaseDir}
	envResolved, err := resolver.ResolveAll(f.Env)
	if err != nil {
		return nil, engine.Release{}, fmt.Errorf("resolve env: %w", err)
	}

	rel := engine.Release{
		Name:         f.Release.Name,
		Version:      f.Release.Version,
		VersionStamp: versionStamp,
		Env:          envResolved,
		Hooks: engine.Hooks{
			PreDeploy:  append([]string{}, f.Hooks.PreDeploy...),
			PostDeploy: append([]string{}, f.Hooks.PostDeploy...),
		},
		RemoteHooks: engine.RemoteHooks{
			PreDeploy:  append([]string{}, f.RemoteHooks.PreDeploy...),
			PostDeploy: append([]string{}, f.RemoteHooks.PostDeploy...),
		},
		HealthCheck: engine.HealthCheck{
			URL:          f.HealthCheck.URL,
			ExpectStatus: defaultIfZero(f.HealthCheck.ExpectStatus, 200),
			TimeoutMS:    parseDurationMSOrDefault(f.HealthCheck.Timeout, 60_000),
			IntervalMS:   parseDurationMSOrDefault(f.HealthCheck.Interval, 2_000),
		},
		Caddy:       append([]caddy.Spec{}, f.Caddy...),
		CaddyServer: f.CaddyServer,
	}
	for _, a := range f.Artifacts {
		mode, err := parseOctalMode(a.Mode)
		if err != nil {
			return nil, engine.Release{}, fmt.Errorf("artifact %q mode: %w", a.Name, err)
		}
		rel.Artifacts = append(rel.Artifacts, engine.Artifact{
			Name:       a.Name,
			Kind:       engine.ArtifactKind(a.Type),
			Source:     f.resolveLocalPath(a.Source),
			Target:     a.Target,
			Mode:       mode,
			PreDeploy:  a.PreDeploy,
			PostDeploy: a.PostDeploy,
		})
	}
	for _, p := range f.Processes {
		strat := engine.RestartStrategy(p.Restart)
		if strat == "" {
			strat = engine.RestartStopStart
		}
		rel.Processes = append(rel.Processes, engine.Process{
			Name:    p.Name,
			Restart: strat,
		})
	}

	eng, err := engine.Build(f.EngineName, f.EngineBlock, engine.BuildContext{
		BaseDir:       f.BaseDir,
		ResolveSecret: resolver.Resolve,
	})
	if err != nil {
		return nil, engine.Release{}, err
	}
	return eng, rel, nil
}

func (f *File) resolveLocalPath(p string) string {
	if filepath.IsAbs(p) {
		return p
	}
	return filepath.Join(f.BaseDir, p)
}

func validKind(k string) bool {
	switch engine.ArtifactKind(k) {
	case engine.KindBinary, engine.KindDirectory, engine.KindArchive, engine.KindImage:
		return true
	}
	return false
}

func defaultIfZero(v, def int) int {
	if v <= 0 {
		return def
	}
	return v
}

func parseDurationMSOrDefault(s string, def int) int {
	s = strings.TrimSpace(s)
	if s == "" {
		return def
	}
	d, err := parseDuration(s)
	if err != nil {
		return def
	}
	return int(d / 1_000_000)
}

func absOrSelf(p string) string {
	if abs, err := filepath.Abs(p); err == nil {
		return abs
	}
	return p
}
