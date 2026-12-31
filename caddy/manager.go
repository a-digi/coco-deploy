package caddy

import (
	"context"
	"fmt"
	"strings"
	"time"
)

// Manager ensures a Spec's block is present and up to date in a
// remote Caddy config file — see Reconcile for the exact detection
// and update rules. Supersedes the earlier insert-once-never-
// reconciled design (plan/coco-deploy-caddy-driver/plan.md's
// original "Explicit tradeoff" section) after a real production
// deploy showed the site was already hand-configured on the host,
// unwrapped, and the naive sentinel-only check couldn't recognize
// that as "already there."
type Manager struct {
	// Now returns the current time, used only for the backup file's
	// timestamp suffix. Overridable in tests so assertions don't
	// depend on wall-clock time; nil uses time.Now.
	Now func() time.Time
}

func (m *Manager) now() time.Time {
	if m.Now != nil {
		return m.Now()
	}
	return time.Now()
}

// Ensure fetches spec.RemotePath's current contents via t and calls
// Reconcile to decide what (if anything) needs to change. If nothing
// changed — spec's block is already present, whether sentinel-wrapped
// or as a pre-existing unmanaged block, and its content already
// matches spec.Block — Ensure returns nil immediately: no write, no
// validate, no reload. Otherwise it:
//  1. backs up the current contents (skipped if the file is missing
//     or empty — nothing to back up),
//  2. writes Reconcile's merged content back,
//  3. runs `caddy validate` against the new file — on failure,
//     restores the previous content (or removes a file that did not
//     exist before) and returns an error without reloading,
//  4. runs spec.ReloadCommand.
//
// spec is validated (and defaulted) at the top of Ensure, so callers
// that construct a Spec directly rather than through config decoding
// don't need to remember to call Validate themselves first.
func (m *Manager) Ensure(ctx context.Context, t Transport, spec Spec) error {
	if err := spec.Validate(); err != nil {
		return fmt.Errorf("caddy: invalid spec: %w", err)
	}

	current, existed, err := readIfExists(ctx, t, spec.RemotePath)
	if err != nil {
		return err
	}
	content := string(current)

	merged, changed := Reconcile(content, spec)
	if !changed {
		return nil
	}

	if len(current) > 0 {
		backupPath := fmt.Sprintf("%s.bak.%d", spec.RemotePath, m.now().Unix())
		if err := t.WriteFile(ctx, backupPath, current, 0o644); err != nil {
			return fmt.Errorf("caddy: backup %s to %s: %w", spec.RemotePath, backupPath, err)
		}
	}

	if err := t.WriteFile(ctx, spec.RemotePath, []byte(merged), 0o644); err != nil {
		return fmt.Errorf("caddy: write %s: %w", spec.RemotePath, err)
	}

	validateCmd := fmt.Sprintf("caddy validate --config %s", shellQuote(spec.RemotePath))
	if _, err := t.Run(ctx, validateCmd); err != nil {
		if !existed {
			if removeErr := removeFile(ctx, t, spec.RemotePath); removeErr != nil {
				return fmt.Errorf("caddy: validate %s failed (%v), AND removing the new file also failed: %w", spec.RemotePath, err, removeErr)
			}
			return fmt.Errorf("caddy: validate %s: %w (the new file was removed again, not reloaded)", spec.RemotePath, err)
		}
		if restoreErr := t.WriteFile(ctx, spec.RemotePath, current, 0o644); restoreErr != nil {
			return fmt.Errorf("caddy: validate %s failed (%v), AND restoring the previous content also failed: %w", spec.RemotePath, err, restoreErr)
		}
		return fmt.Errorf("caddy: validate %s: %w (previous content restored, not reloaded)", spec.RemotePath, err)
	}

	if _, err := t.Run(ctx, spec.ReloadCommand); err != nil {
		return fmt.Errorf("caddy: reload via %q: %w", spec.ReloadCommand, err)
	}

	return nil
}

// shellQuote single-quotes s for safe embedding in a remote shell
// command, escaping any embedded single quotes — same approach
// engine/ssh's own (unexported) shellQuote uses, duplicated here
// rather than imported so this package stays independent of
// engine/ssh beyond the Transport interface it structurally satisfies.
func shellQuote(s string) string {
	var b strings.Builder
	b.WriteByte('\'')
	for _, r := range s {
		if r == '\'' {
			b.WriteString(`'\''`)
			continue
		}
		b.WriteRune(r)
	}
	b.WriteByte('\'')
	return b.String()
}
