// Package engine declares the deployment-driver interface and
// the engine-neutral types every driver consumes.
//
// The engine layer is intentionally domain-agnostic: it knows
// nothing about "frontend" or "backend" or any application-
// specific concept. Engines see Releases composed of Artifacts
// and Processes — operator-supplied labels stay opaque strings.
//
// Adding a new engine (AWS ECS, Kubernetes, Cloud Run, fly.io,
// etc.) is three steps:
//
//  1. Create a sub-package under engine/<name>/.
//  2. Implement Engine.
//  3. Self-register at init() via engine.Register("<name>", ...).
//
// The orchestrator and CLI never branch on the engine type.
package engine

import (
	"context"
	"io/fs"

	"github.com/a-digi/coco-deploy/caddy"
)

// Release is the unit a single deploy invocation acts on. The
// orchestrator passes a fully-resolved Release to every Engine
// method — secrets dereferenced, paths absolute, hooks
// validated. Engines must treat the Release as read-only.
type Release struct {
	Name         string
	Version      string
	VersionStamp string
	Artifacts    []Artifact
	Processes    []Process
	Env          map[string]string
	Hooks        Hooks
	RemoteHooks  RemoteHooks
	HealthCheck  HealthCheck
	// Caddy lists zero or more managed Caddy config blocks the
	// runner ensures exist before the health check — see the caddy
	// package. Most releases have none.
	Caddy []caddy.Spec
	// CaddyServer is the Caddy version the host needs. nil: not checked.
	CaddyServer *caddy.ServerSpec
}

// Artifact is one immutable bag of bytes plus where + how it
// lands on the target.
type Artifact struct {
	Name       string
	Kind       ArtifactKind
	Source     string
	Target     string
	Mode       fs.FileMode
	PreDeploy  string
	PostDeploy string
}

// ArtifactKind tells the engine which transport to use.
type ArtifactKind string

const (
	KindBinary    ArtifactKind = "binary"
	KindDirectory ArtifactKind = "directory"
	KindArchive   ArtifactKind = "archive"
	KindImage     ArtifactKind = "image"
)

// Process is a long-running thing the engine starts / restarts
// / stops as part of the deploy.
type Process struct {
	Name    string
	Restart RestartStrategy
}

// RestartStrategy lets the operator pick how the engine should
// roll the process.
type RestartStrategy string

const (
	RestartStopStart RestartStrategy = "stop-start"
	RestartReload    RestartStrategy = "reload"
	RestartRolling   RestartStrategy = "rolling"
)

// Hooks are operator-supplied shell commands run locally by the runner.
type Hooks struct {
	PreDeploy  []string
	PostDeploy []string
}

// RemoteHooks carries the same shape as Hooks but is run by the
// engine on the remote target.
type RemoteHooks struct {
	PreDeploy  []string
	PostDeploy []string
}

// HealthCheck describes the post-deploy probe.
type HealthCheck struct {
	URL          string
	ExpectStatus int
	TimeoutMS    int
	IntervalMS   int
}

// Engine is the deployment driver contract.
type Engine interface {
	Name() string
	Preflight(ctx context.Context, rel Release) error
	UploadArtifacts(ctx context.Context, rel Release) error
	RenderEnv(ctx context.Context, rel Release) error
	StartProcesses(ctx context.Context, rel Release) error
	HealthCheck(ctx context.Context, rel Release) error
	Rollback(ctx context.Context, rel Release) error
	Status(ctx context.Context) (StatusReport, error)
	Close() error
}

// StatusReport is what `deploy status` renders.
type StatusReport struct {
	Engine          string
	Target          string
	CurrentVersion  string
	PreviousVersion string
	DeployedAt      string
	Healthy         bool
	Notes           map[string]string
}
