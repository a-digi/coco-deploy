package engine

import (
	"errors"
	"fmt"
	"sort"
	"sync"

	"gopkg.in/yaml.v3"
)

// BuildContext carries surrounding-file information an engine
// factory may need in addition to the engine's own YAML block.
type BuildContext struct {
	BaseDir       string
	ResolveSecret func(value string) (string, error)
}

// Factory builds an Engine from the engine-specific YAML block.
type Factory func(raw *yaml.Node, ctx BuildContext) (Engine, error)

var (
	registryMu sync.RWMutex
	registry   = map[string]Factory{}
)

// Register adds an engine factory to the global registry.
func Register(name string, f Factory) {
	if name == "" {
		panic("engine.Register: empty name")
	}
	if f == nil {
		panic("engine.Register: nil factory for " + name)
	}
	registryMu.Lock()
	defer registryMu.Unlock()
	if _, dup := registry[name]; dup {
		panic("engine.Register: duplicate engine name " + name)
	}
	registry[name] = f
}

// ErrUnknownEngine is returned by Build when the YAML
// discriminator doesn't match any registered factory.
var ErrUnknownEngine = errors.New("engine: unknown engine name")

// ErrRollbackUnsupported is the sentinel an engine returns from
// Rollback when its target environment has no rollback story.
var ErrRollbackUnsupported = errors.New("engine: rollback not supported by this engine")

// Build constructs an Engine for the discriminator name.
func Build(name string, raw *yaml.Node, ctx BuildContext) (Engine, error) {
	registryMu.RLock()
	f, ok := registry[name]
	registryMu.RUnlock()
	if !ok {
		return nil, fmt.Errorf("%w %q (registered: %v)", ErrUnknownEngine, name, KnownEngines())
	}
	return f(raw, ctx)
}

// KnownEngines returns the sorted list of registered engine names.
func KnownEngines() []string {
	registryMu.RLock()
	defer registryMu.RUnlock()
	out := make([]string, 0, len(registry))
	for name := range registry {
		out = append(out, name)
	}
	sort.Strings(out)
	return out
}
