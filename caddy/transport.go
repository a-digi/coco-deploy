// Package caddy manages a single, idempotent block of config inside
// a remote Caddyfile — ensuring a caller-supplied block is present
// exactly once, without disturbing anything else already in the
// file.
//
// This is deliberately not an engine.Engine: it doesn't ship a
// release, it manages a sidecar reverse-proxy's config alongside
// whatever engine does. See plan/coco-deploy-caddy-driver/plan.md
// for the full design and the reasoning behind that split.
package caddy

import (
	"context"
	"os"
)

// Transport is the minimal remote-file/command surface Manager needs.
// *ssh.Client (github.com/a-digi/coco-deploy/engine/ssh) already
// satisfies this — its ReadFile/WriteFile/Run methods match exactly
// — so no adapter is required to use it here. Kept as its own
// interface rather than depending on engine/ssh directly so this
// package stays engine-agnostic, matching the rest of coco-deploy's
// pluggable philosophy: any transport that can read a file, write a
// file, and run a command can drive a Manager.
type Transport interface {
	// ReadFile returns path's full contents. Callers must treat a
	// "file does not exist" error as a valid, expected state (a
	// fresh host that has never had a managed block written to it
	// yet) rather than a failure.
	ReadFile(ctx context.Context, path string) ([]byte, error)
	// WriteFile replaces path's full contents.
	WriteFile(ctx context.Context, path string, data []byte, mode os.FileMode) error
	// Run executes cmd on the remote host and returns its combined
	// stdout+stderr output.
	Run(ctx context.Context, cmd string) (stdout string, err error)
}
