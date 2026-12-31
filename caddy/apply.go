package caddy

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
)

// Applied remembers the Caddy files as they were before Apply, so that
// a deploy which fails later can bring them back with Undo.
type Applied struct {
	transport Transport
	files     []appliedFile
}

type appliedFile struct {
	path          string
	reloadCommand string
	existed       bool
	before        []byte
	after         []byte
}

// Apply ensures all specs, in order. Either all of them are in place
// afterwards, or none: if one fails, every file gets its previous
// content back and the error says so.
func (m *Manager) Apply(ctx context.Context, t Transport, specs []Spec) (*Applied, error) {
	applied := &Applied{transport: t}
	for i := range specs {
		if err := specs[i].Validate(); err != nil {
			return nil, fmt.Errorf("block[%d] (%s): %w", i, specs[i].BlockID, err)
		}
		if err := applied.remember(ctx, specs[i]); err != nil {
			return nil, err
		}
	}
	for i, spec := range specs {
		if err := m.Ensure(ctx, t, spec); err != nil {
			err = fmt.Errorf("block[%d] (%s): %w", i, spec.BlockID, err)
			if undoErr := applied.restore(ctx, false); undoErr != nil {
				return nil, fmt.Errorf("%w (going back also failed: %v)", err, undoErr)
			}
			return nil, err
		}
	}
	for i := range applied.files {
		f := &applied.files[i]
		after, _, err := readIfExists(ctx, t, f.path)
		if err != nil {
			return nil, errors.Join(err, applied.restore(ctx, false))
		}
		f.after = after
	}
	return applied, nil
}

// Undo brings back the content from before Apply and reloads Caddy. A
// file that somebody else changed since then is left alone and reported.
func (a *Applied) Undo(ctx context.Context) error {
	return a.restore(ctx, true)
}

func (a *Applied) remember(ctx context.Context, spec Spec) error {
	for _, f := range a.files {
		if f.path == spec.RemotePath {
			return nil
		}
	}
	before, existed, err := readIfExists(ctx, a.transport, spec.RemotePath)
	if err != nil {
		return err
	}
	a.files = append(a.files, appliedFile{
		path: spec.RemotePath, reloadCommand: spec.ReloadCommand, existed: existed, before: before,
	})
	return nil
}

func (a *Applied) restore(ctx context.Context, onlyOwnContent bool) error {
	var errs []error
	for _, f := range a.files {
		if err := a.restoreFile(ctx, f, onlyOwnContent); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

func (a *Applied) restoreFile(ctx context.Context, f appliedFile, onlyOwnContent bool) error {
	current, exists, err := readIfExists(ctx, a.transport, f.path)
	if err != nil {
		return err
	}
	if exists == f.existed && bytes.Equal(current, f.before) {
		return nil
	}
	if onlyOwnContent && !bytes.Equal(current, f.after) {
		return fmt.Errorf("caddy: %s was changed by somebody else meanwhile and is left as it is", f.path)
	}
	// A file that did not exist is emptied first: Caddy can only drop
	// the new sites by loading a file, so it is removed after the reload.
	if err := a.transport.WriteFile(ctx, f.path, f.before, 0o644); err != nil {
		return fmt.Errorf("caddy: restore %s: %w", f.path, err)
	}
	_, reloadErr := a.transport.Run(ctx, f.reloadCommand)
	if !f.existed {
		if err := removeFile(ctx, a.transport, f.path); err != nil {
			return err
		}
	}
	if reloadErr != nil {
		return fmt.Errorf("caddy: %s has its previous content again, but the reload via %q failed: %w", f.path, f.reloadCommand, reloadErr)
	}
	return nil
}

func readIfExists(ctx context.Context, t Transport, path string) (content []byte, exists bool, err error) {
	content, err = t.ReadFile(ctx, path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, fmt.Errorf("caddy: read %s: %w", path, err)
	}
	return content, true, nil
}

func removeFile(ctx context.Context, t Transport, path string) error {
	if _, err := t.Run(ctx, "rm -f "+shellQuote(path)); err != nil {
		return fmt.Errorf("caddy: remove %s: %w", path, err)
	}
	return nil
}
