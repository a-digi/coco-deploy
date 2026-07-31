package caddy

import "strings"

const markerPrefix = "coco-deploy"

func beginMarker(blockID string) string {
	return "# >>> " + markerPrefix + ":" + blockID + " BEGIN — managed by coco-deploy, do not edit by hand"
}

func endMarker(blockID string) string {
	return "# <<< " + markerPrefix + ":" + blockID + " END"
}

// Detect reports whether content already has blockID's managed
// (sentinel-wrapped) block, regardless of whether its content still
// matches what's currently configured — use Reconcile to also check
// that.
func Detect(content, blockID string) bool {
	_, _, _, found := FindManagedBlock(content, blockID)
	return found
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
// Append is unconditional — it does not check whether the block (or
// an equivalent unmanaged block) is already present. Callers should
// go through Reconcile, which decides whether Append is even needed.
func Append(content, blockID, block string) string {
	wrapped := Wrap(blockID, block)
	trimmed := strings.TrimRight(content, "\n")
	if trimmed == "" {
		return wrapped
	}
	return trimmed + "\n\n" + wrapped
}

// FindManagedBlock locates blockID's sentinel-wrapped block within
// content, if present. start/end are byte offsets spanning from the
// BEGIN marker's own line through the END marker's own line
// inclusive (including its trailing newline, if any) — replacing
// content[start:end] with a freshly Wrap()-ed block cleanly swaps
// the whole managed region in place. inner is the block's own
// content with its trailing newline trimmed, directly comparable
// against strings.TrimRight(spec.Block, "\n").
func FindManagedBlock(content, blockID string) (start, end int, inner string, found bool) {
	begin := beginMarker(blockID)
	endMark := endMarker(blockID)

	beginIdx := strings.Index(content, begin)
	if beginIdx < 0 {
		return 0, 0, "", false
	}
	lineStart := strings.LastIndexByte(content[:beginIdx], '\n') + 1

	afterBegin := beginIdx + len(begin)
	nl := strings.IndexByte(content[afterBegin:], '\n')
	if nl < 0 {
		return 0, 0, "", false
	}
	innerStart := afterBegin + nl + 1

	relEndIdx := strings.Index(content[innerStart:], endMark)
	if relEndIdx < 0 {
		return 0, 0, "", false
	}
	endIdx := innerStart + relEndIdx
	inner = strings.TrimSuffix(content[innerStart:endIdx], "\n")

	afterEnd := endIdx + len(endMark)
	lineEnd := afterEnd
	if nl2 := strings.IndexByte(content[afterEnd:], '\n'); nl2 >= 0 {
		lineEnd = afterEnd + nl2 + 1
	}

	return lineStart, lineEnd, inner, true
}

// AddressOf returns a Caddyfile block's site address — everything
// before its first "{", trimmed. Used by Reconcile to locate any
// existing, unmanaged block for the same site so it can be updated
// or left alone instead of blindly appended as a duplicate.
func AddressOf(block string) string {
	if idx := strings.IndexByte(block, '{'); idx >= 0 {
		return strings.TrimSpace(block[:idx])
	}
	return strings.TrimSpace(block)
}

// FindRawBlock locates an existing, unmanaged (non-sentinel-wrapped)
// Caddyfile block opened by exactly "<address> {" on its own line,
// using brace-depth counting to find its matching closing "}".
// start/end are byte offsets spanning the address line through the
// closing-brace line inclusive (including its trailing newline, if
// present) — replacing content[start:end] cleanly swaps the whole
// block in place.
//
// This is a best-effort, line-oriented matcher, not a full Caddyfile
// parser: every "{"/"}" found is assumed structural (a directive or
// matcher), never inside a quoted string literal — true for every
// block this driver manages today. It also only recognizes the
// "<address> {" single-line opening form, matching every block this
// codebase's own examples and real production config ever use.
func FindRawBlock(content, address string) (start, end int, found bool) {
	marker := address + " {"
	pos := 0
	for pos < len(content) {
		line, lineEnd, isLast := nextLine(content, pos)
		if strings.TrimSpace(line) == marker {
			return findBlockEnd(content, pos, lineEnd)
		}
		pos = lineEnd
		if isLast {
			break
		}
	}
	return 0, 0, false
}

func findBlockEnd(content string, start, afterOpenLine int) (int, int, bool) {
	depth := 1
	pos := afterOpenLine
	for pos < len(content) {
		line, lineEnd, isLast := nextLine(content, pos)
		depth += strings.Count(line, "{") - strings.Count(line, "}")
		pos = lineEnd
		if depth <= 0 {
			return start, pos, true
		}
		if isLast {
			break
		}
	}
	return 0, 0, false
}

// nextLine returns the line starting at pos (including its trailing
// newline, if any), the offset just past it, and whether content has
// no more lines after it.
func nextLine(content string, pos int) (line string, lineEnd int, isLast bool) {
	nl := strings.IndexByte(content[pos:], '\n')
	if nl < 0 {
		return content[pos:], len(content), true
	}
	return content[pos : pos+nl+1], pos + nl + 1, false
}

// Reconcile computes the content that should be written to make
// spec's block present and up to date in the given current content,
// and whether a write is needed at all.
//
// Detection order:
//  1. A previously-managed (sentinel-wrapped) block for spec.BlockID.
//     If its content differs from spec.Block, it's replaced in place
//     (still sentinel-wrapped) — the "update it" path for anything
//     coco-deploy itself wrote before.
//  2. An unmanaged block matching spec.Block's site address (see
//     AddressOf) — matches hand-configured or pre-existing
//     production blocks coco-deploy never touched. If its content
//     differs from spec.Block, it's replaced in place, now
//     sentinel-wrapped going forward. If it already matches, it's
//     left completely untouched — not even wrapped — per "if it's
//     already there and correct, don't touch it."
//  3. Neither exists — spec's block is appended at the end,
//     sentinel-wrapped.
func Reconcile(content string, spec Spec) (merged string, changed bool) {
	want := strings.TrimRight(spec.Block, "\n")

	if start, end, inner, found := FindManagedBlock(content, spec.BlockID); found {
		if inner == want {
			return content, false
		}
		return content[:start] + Wrap(spec.BlockID, spec.Block) + content[end:], true
	}

	address := AddressOf(spec.Block)
	if start, end, found := FindRawBlock(content, address); found {
		existing := strings.TrimRight(content[start:end], "\n")
		if existing == want {
			return content, false
		}
		return content[:start] + Wrap(spec.BlockID, spec.Block) + content[end:], true
	}

	return Append(content, spec.BlockID, spec.Block), true
}
