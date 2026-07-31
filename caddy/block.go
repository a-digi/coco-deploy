package caddy

import "strings"

const markerPrefix = "coco-deploy"

func beginMarker(blockID string) string {
	return "# >>> " + markerPrefix + ":" + blockID + " BEGIN — managed by coco-deploy, do not edit by hand"
}

func endMarker(blockID string) string {
	return "# <<< " + markerPrefix + ":" + blockID + " END"
}

// Detect reports whether content already has blockID's managed block
// — checked by the BEGIN marker's presence alone; the END marker and
// the block's own content are never inspected. Manager treats a true
// result as "leave this host alone entirely" for blockID, per the
// insert-once-never-reconciled design (see
// plan/coco-deploy-caddy-driver/plan.md's "Explicit tradeoff"
// section) — it never diffs the existing block against what's
// currently configured.
func Detect(content, blockID string) bool {
	return strings.Contains(content, beginMarker(blockID))
}

// Wrap returns block framed by blockID's sentinel comment markers,
// exactly as it will appear once written to the remote file.
func Wrap(blockID, block string) string {
	var b strings.Builder
	b.WriteString(beginMarker(blockID))
	b.WriteByte('\n')
	b.WriteString(strings.TrimRight(block, "\n"))
	b.WriteByte('\n')
	b.WriteString(endMarker(blockID))
	b.WriteByte('\n')
	return b.String()
}

// Append returns content with blockID's wrapped block added at the
// end, separated from any existing content by exactly one blank
// line (existing trailing blank lines are normalized away first, so
// repeated fresh-file/near-empty-file edge cases can't accumulate
// extra whitespace).
//
// Append is unconditional — it does not call Detect itself. Callers
// must check Detect first; keeping the two separate means a missed
// check produces a visibly duplicated block (easy to spot and fix)
// rather than Append silently no-op'ing in a way that could mask a
// caller bug.
func Append(content, blockID, block string) string {
	wrapped := Wrap(blockID, block)
	trimmed := strings.TrimRight(content, "\n")
	if trimmed == "" {
		return wrapped
	}
	return trimmed + "\n\n" + wrapped
}
