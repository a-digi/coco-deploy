// Package enginetest provides a test-only engine.Engine implementation
// that records every call it receives and lets tests force per-stage
// failures via the Fail* fields.
//
// The Engine is deliberately NOT registered with engine.Register at
// package init — tests that want a discoverable engine call Register()
// themselves. Runner tests use Engine directly without touching the
// registry.
package enginetest

import (
	"context"
	"sync"

	"gopkg.in/yaml.v3"

	"github.com/a-digi/coco-deploy/engine"
)

// Engine captures a transcript of method calls plus per-stage
// failure injection points. Safe for concurrent use.
type Engine struct {
	mu sync.Mutex

	// Calls records the ordered method names the runner invoked.
	Calls []string

	// LastRelease is the Release the last lifecycle call received.
	LastRelease engine.Release

	// Fail* force the named method to return the stored error.
	FailPreflight       error
	FailUploadArtifacts error
	FailRenderEnv       error
	FailStartProcesses  error
	FailHealthCheck     error
	FailRollback        error
}

func (e *Engine) record(name string, rel engine.Release) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.Calls = append(e.Calls, name)
	e.LastRelease = rel
}

// Name satisfies engine.Engine.
func (e *Engine) Name() string { return "mock" }

func (e *Engine) Preflight(_ context.Context, rel engine.Release) error {
	e.record("Preflight", rel)
	return e.FailPreflight
}

func (e *Engine) UploadArtifacts(_ context.Context, rel engine.Release) error {
	e.record("UploadArtifacts", rel)
	return e.FailUploadArtifacts
}

func (e *Engine) RenderEnv(_ context.Context, rel engine.Release) error {
	e.record("RenderEnv", rel)
	return e.FailRenderEnv
}

func (e *Engine) StartProcesses(_ context.Context, rel engine.Release) error {
	e.record("StartProcesses", rel)
	return e.FailStartProcesses
}

func (e *Engine) HealthCheck(_ context.Context, rel engine.Release) error {
	e.record("HealthCheck", rel)
	return e.FailHealthCheck
}

func (e *Engine) Rollback(_ context.Context, rel engine.Release) error {
	e.record("Rollback", rel)
	return e.FailRollback
}

func (e *Engine) Status(_ context.Context) (engine.StatusReport, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.Calls = append(e.Calls, "Status")
	return engine.StatusReport{Engine: "mock"}, nil
}

func (e *Engine) Close() error {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.Calls = append(e.Calls, "Close")
	return nil
}

// CallsCopy returns a snapshot of the call transcript.
func (e *Engine) CallsCopy() []string {
	e.mu.Lock()
	defer e.mu.Unlock()
	out := make([]string, len(e.Calls))
	copy(out, e.Calls)
	return out
}

var registerOnce sync.Once

// Register wires the mock factory into the global engine registry
// under "mock". Guarded by sync.Once so multiple test packages can
// call it without the duplicate-name panic.
func Register() {
	registerOnce.Do(func() {
		engine.Register("mock", func(_ *yaml.Node, _ engine.BuildContext) (engine.Engine, error) {
			return &Engine{}, nil
		})
	})
}
