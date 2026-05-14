// Package secrets resolves operator-supplied env-var values
// that may carry a `<scheme>:` prefix indicating where the
// real value lives.
//
// Three schemes:
//
//	literal:VALUE   pass VALUE through unchanged (the default
//	                when no prefix is present)
//	env:NAME        read os.Getenv(NAME); empty / unset is an
//	                error so misconfiguration is loud
//	file:PATH       read the file at PATH (relative to the
//	                YAML config's directory) and trim trailing
//	                newline; missing / unreadable is an error
package secrets

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// ErrUnsupportedScheme is returned when a value carries an
// unrecognised `<scheme>:` prefix.
var ErrUnsupportedScheme = errors.New("secrets: unsupported scheme")

// Resolver dereferences one secret value at a time.
type Resolver struct {
	BaseDir string
	// Env overrides os.Getenv for tests. Nil means use the
	// real process env.
	Env func(string) string
}

// Resolve returns the plaintext value for a single map entry.
func (r *Resolver) Resolve(value string) (string, error) {
	scheme, body, hasScheme := splitScheme(value)
	if !hasScheme {
		return value, nil
	}
	switch scheme {
	case "literal":
		return body, nil
	case "env":
		return r.resolveEnv(body)
	case "file":
		return r.resolveFile(body)
	}
	return "", fmt.Errorf("%w %q", ErrUnsupportedScheme, scheme)
}

// ResolveAll resolves every value in m, returning a fresh map.
func (r *Resolver) ResolveAll(m map[string]string) (map[string]string, error) {
	out := make(map[string]string, len(m))
	for k, v := range m {
		resolved, err := r.Resolve(v)
		if err != nil {
			return nil, fmt.Errorf("env %q: %w", k, err)
		}
		out[k] = resolved
	}
	return out, nil
}

func (r *Resolver) resolveEnv(name string) (string, error) {
	getEnv := os.Getenv
	if r.Env != nil {
		getEnv = r.Env
	}
	val := getEnv(name)
	if val == "" {
		return "", fmt.Errorf("env var %q not set", name)
	}
	return val, nil
}

func (r *Resolver) resolveFile(rel string) (string, error) {
	path := rel
	if !filepath.IsAbs(path) {
		path = filepath.Join(r.BaseDir, path)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return "", fmt.Errorf("read %q: %w", path, err)
	}
	return strings.TrimRight(string(data), "\r\n"), nil
}

func splitScheme(value string) (scheme, body string, ok bool) {
	for _, s := range knownSchemes {
		if strings.HasPrefix(value, s+":") {
			return s, value[len(s)+1:], true
		}
	}
	return "", value, false
}

var knownSchemes = []string{"literal", "env", "file"}
