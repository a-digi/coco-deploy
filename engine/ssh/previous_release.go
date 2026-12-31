package ssh

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path"
	"sort"
	"strings"

	"github.com/a-digi/coco-deploy/engine"
)

// previousReleaseFile lies in every release and names the one that was
// running before it. The next older folder is not enough: it can belong to
// a deploy that failed.
const previousReleaseFile = ".previous-release"

func (e *Engine) rememberPreviousRelease(ctx context.Context, stamp string) error {
	previous := ""
	if e.prevRelease != "" {
		previous = path.Base(e.prevRelease)
	}
	if previous == stamp {
		return nil
	}
	file := path.Join(e.paths.releaseDir(stamp), previousReleaseFile)
	return e.client.WriteFile(ctx, file, []byte(previous+"\n"), 0o644)
}

// RollbackToPrevious goes from the running release back to the one that
// ran before it, and returns its name. Rollback in contrast belongs to a
// deploy that is failing right now.
func (e *Engine) RollbackToPrevious(ctx context.Context, rel engine.Release) (string, error) {
	if e.cfg.Layout == LayoutFlat {
		return "", fmt.Errorf("%w: layout flat keeps no older release", engine.ErrRollbackUnsupported)
	}
	if err := e.ensureClient(ctx); err != nil {
		return "", err
	}
	running := e.client.ReadlinkSafe(e.paths.current)
	if running == "" {
		return "", errors.New("nothing is deployed yet")
	}
	previous, err := e.previousRelease(ctx, path.Base(running))
	if err != nil {
		return "", err
	}
	if previous == "" {
		return "", fmt.Errorf("there is no release before %s", path.Base(running))
	}
	if err := e.switchTo(ctx, e.paths.releaseDir(previous), rel); err != nil {
		if backErr := e.switchTo(ctx, running, rel); backErr != nil {
			return "", fmt.Errorf("%s does not start: %w (going back to %s also failed: %v)", previous, err, path.Base(running), backErr)
		}
		return "", fmt.Errorf("%s does not start, %s is running again: %w", previous, path.Base(running), err)
	}
	return previous, nil
}

// previousRelease returns "" if there is none. Releases from before this
// file existed fall back to the next older folder.
func (e *Engine) previousRelease(ctx context.Context, running string) (string, error) {
	releases, err := e.client.ListDir(e.paths.releases)
	if err != nil {
		return "", fmt.Errorf("list releases: %w", err)
	}
	noted, err := e.client.ReadFile(ctx, path.Join(e.paths.releaseDir(running), previousReleaseFile))
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return "", err
	}
	if err != nil {
		sort.Sort(sort.Reverse(sort.StringSlice(releases)))
		for _, name := range releases {
			if name < running {
				return name, nil
			}
		}
		return "", nil
	}
	previous := strings.TrimSpace(string(noted))
	if previous == "" {
		return "", nil
	}
	for _, name := range releases {
		if name == previous {
			return previous, nil
		}
	}
	return "", fmt.Errorf("the release before %s was %s, but its folder is gone", running, previous)
}

func (e *Engine) switchTo(ctx context.Context, releaseDir string, rel engine.Release) error {
	if err := e.client.Symlink(ctx, releaseDir, e.paths.current); err != nil {
		return fmt.Errorf("rollback symlink: %w", err)
	}
	for _, p := range rel.Processes {
		if err := e.restartUnit(ctx, p); err != nil {
			return fmt.Errorf("rollback restart %q: %w", p.Name, err)
		}
	}
	return nil
}
