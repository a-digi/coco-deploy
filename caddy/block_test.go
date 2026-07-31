package caddy

import (
	"strings"
	"testing"
)

func TestDetect_FalseOnEmptyContent(t *testing.T) {
	if Detect("", "coco-iam") {
		t.Fatal("Detect() on empty content = true, want false")
	}
}

func TestDetect_FalseWhenBlockIDDiffers(t *testing.T) {
	content := Wrap("coco-iam", "coco-iam.example.com { reverse_proxy localhost:2026 }")
	if Detect(content, "some-other-app") {
		t.Fatal("Detect() with a different block_id = true, want false")
	}
}

func TestDetect_TrueWhenPresent(t *testing.T) {
	content := "some.other.site { }\n\n" + Wrap("coco-iam", "coco-iam.example.com { reverse_proxy localhost:2026 }")
	if !Detect(content, "coco-iam") {
		t.Fatal("Detect() = false, want true when the block is present alongside unrelated content")
	}
}

func TestWrap_FramesBlockWithSentinelMarkers(t *testing.T) {
	got := Wrap("coco-iam", "coco-iam.example.com {\n  reverse_proxy localhost:2026\n}")
	wantLines := []string{
		"# >>> coco-deploy:coco-iam BEGIN — managed by coco-deploy, do not edit by hand",
		"coco-iam.example.com {",
		"  reverse_proxy localhost:2026",
		"}",
		"# <<< coco-deploy:coco-iam END",
		"",
	}
	want := strings.Join(wantLines, "\n")
	if got != want {
		t.Fatalf("Wrap() = %q, want %q", got, want)
	}
}

func TestWrap_TrimsTrailingNewlinesFromBlockBeforeFraming(t *testing.T) {
	got := Wrap("coco-iam", "a-line\n\n\n")
	if !strings.HasSuffix(got, "a-line\n# <<< coco-deploy:coco-iam END\n") {
		t.Fatalf("Wrap() = %q, want trailing newlines in the block collapsed before the END marker", got)
	}
}

func TestAppend_EmptyContentReturnsJustTheWrappedBlock(t *testing.T) {
	got := Append("", "coco-iam", "block-body")
	want := Wrap("coco-iam", "block-body")
	if got != want {
		t.Fatalf("Append(empty) = %q, want %q", got, want)
	}
}

func TestAppend_SeparatesFromExistingContentByOneBlankLine(t *testing.T) {
	got := Append("existing.site { }", "coco-iam", "block-body")
	want := "existing.site { }\n\n" + Wrap("coco-iam", "block-body")
	if got != want {
		t.Fatalf("Append() = %q, want %q", got, want)
	}
}

func TestAppend_NormalizesExistingTrailingBlankLines(t *testing.T) {
	got := Append("existing.site { }\n\n\n\n", "coco-iam", "block-body")
	want := "existing.site { }\n\n" + Wrap("coco-iam", "block-body")
	if got != want {
		t.Fatalf("Append() with excess trailing blank lines = %q, want exactly one blank line separator: %q", got, want)
	}
}

func TestAppend_HandlesContentWithNoTrailingNewline(t *testing.T) {
	got := Append("existing.site { }", "coco-iam", "block-body")
	if !strings.Contains(got, "existing.site { }\n\n#") {
		t.Fatalf("Append() on content with no trailing newline = %q, want a clean blank-line separator inserted", got)
	}
}

func TestAppend_IsUnconditional_CallerMustCheckDetectFirst(t *testing.T) {
	once := Append("", "coco-iam", "block-body")
	twice := Append(once, "coco-iam", "block-body")
	if strings.Count(twice, "coco-iam BEGIN") != 2 {
		t.Fatalf("Append() called twice without a Detect() check produced %d BEGIN markers, want 2 (documenting that Append does not guard against duplicates itself)", strings.Count(twice, "coco-iam BEGIN"))
	}
}

func TestAddressOf_ExtractsEverythingBeforeFirstBrace(t *testing.T) {
	got := AddressOf("coco-iam-api.t-digi.com {\n  reverse_proxy 0.0.0.0:2026\n}")
	if got != "coco-iam-api.t-digi.com" {
		t.Fatalf("AddressOf() = %q, want %q", got, "coco-iam-api.t-digi.com")
	}
}

func TestAddressOf_NoBraceReturnsTrimmedWholeString(t *testing.T) {
	got := AddressOf("  just-an-address  ")
	if got != "just-an-address" {
		t.Fatalf("AddressOf() = %q, want %q", got, "just-an-address")
	}
}

func TestFindManagedBlock_NotFoundOnEmptyContent(t *testing.T) {
	if _, _, _, found := FindManagedBlock("", "coco-iam"); found {
		t.Fatal("FindManagedBlock() on empty content found = true, want false")
	}
}

func TestFindManagedBlock_NotFoundWhenBlockIDDiffers(t *testing.T) {
	content := Wrap("coco-iam", "coco-iam.example.com { reverse_proxy localhost:2026 }")
	if _, _, _, found := FindManagedBlock(content, "some-other-app"); found {
		t.Fatal("FindManagedBlock() with a different block_id found = true, want false")
	}
}

func TestFindManagedBlock_ExtractsSpanAndInnerContent(t *testing.T) {
	block := "coco-iam.example.com {\n  reverse_proxy localhost:2026\n}"
	content := "unrelated.example.com { }\n\n" + Wrap("coco-iam", block) + "\nafter.example.com { }\n"

	start, end, inner, found := FindManagedBlock(content, "coco-iam")
	if !found {
		t.Fatal("FindManagedBlock() found = false, want true")
	}
	if inner != block {
		t.Fatalf("inner = %q, want %q", inner, block)
	}
	if !strings.HasPrefix(content[start:end], beginMarker("coco-iam")) {
		t.Fatalf("content[start:end] = %q, want it to start with the BEGIN marker", content[start:end])
	}
	if !strings.HasSuffix(content[start:end], endMarker("coco-iam")+"\n") {
		t.Fatalf("content[start:end] = %q, want it to end with the END marker's line", content[start:end])
	}
	if content[:start]+"REPLACED"+content[end:] != "unrelated.example.com { }\n\nREPLACED\nafter.example.com { }\n" {
		t.Fatalf("splicing content[start:end] didn't cleanly isolate the managed block; got %q", content[:start]+"REPLACED"+content[end:])
	}
}

func TestFindRawBlock_NotFoundWhenAddressAbsent(t *testing.T) {
	if _, _, found := FindRawBlock("some.other.site { }", "coco-iam.example.com"); found {
		t.Fatal("FindRawBlock() found = true, want false")
	}
}

func TestFindRawBlock_FindsSimpleBlock(t *testing.T) {
	content := "coco-iam.example.com {\n\troot * /app\n\tfile_server\n}\n"
	start, end, found := FindRawBlock(content, "coco-iam.example.com")
	if !found {
		t.Fatal("FindRawBlock() found = false, want true")
	}
	if content[start:end] != content {
		t.Fatalf("content[start:end] = %q, want the whole block %q", content[start:end], content)
	}
}

func TestFindRawBlock_HandlesNestedBraces(t *testing.T) {
	content := "coco-iam-api.t-digi.com {\n" +
		"    @cors_preflight {\n" +
		"        method OPTIONS\n" +
		"    }\n" +
		"    reverse_proxy 0.0.0.0:2026 {\n" +
		"        header_down -Access-Control-Allow-Origin\n" +
		"    }\n" +
		"}\n" +
		"next.example.com { respond \"ok\" }\n"
	start, end, found := FindRawBlock(content, "coco-iam-api.t-digi.com")
	if !found {
		t.Fatal("FindRawBlock() found = false, want true")
	}
	got := content[start:end]
	if !strings.HasSuffix(got, "}\n") || strings.Contains(got, "next.example.com") {
		t.Fatalf("FindRawBlock() span = %q, want it to stop at the outer block's own closing brace, before the next site", got)
	}
}

func TestFindRawBlock_ExactAddressMatch_NoFalsePositiveOnPrefixOverlap(t *testing.T) {
	content := "coco-iam-api.t-digi.com {\n  respond \"hi\"\n}\n"
	if _, _, found := FindRawBlock(content, "coco-iam.t-digi.com"); found {
		t.Fatal("FindRawBlock() matched a different (prefix-overlapping) domain, want no match")
	}
}

func TestFindRawBlock_NoTrailingNewlineAtEOF(t *testing.T) {
	content := "coco-iam.example.com {\n  respond \"hi\"\n}"
	start, end, found := FindRawBlock(content, "coco-iam.example.com")
	if !found {
		t.Fatal("FindRawBlock() found = false, want true")
	}
	if content[start:end] != content {
		t.Fatalf("content[start:end] = %q, want the whole block %q", content[start:end], content)
	}
}

func TestReconcile_EmptyContent_AppendsWrapped(t *testing.T) {
	spec := Spec{BlockID: "coco-iam", Block: "coco-iam.example.com {\n  respond \"hi\"\n}"}
	merged, changed := Reconcile("", spec)
	if !changed {
		t.Fatal("Reconcile() changed = false, want true for empty content")
	}
	if merged != Wrap(spec.BlockID, spec.Block) {
		t.Fatalf("Reconcile() = %q, want %q", merged, Wrap(spec.BlockID, spec.Block))
	}
}

func TestReconcile_ManagedBlockIdenticalIsNoOp(t *testing.T) {
	spec := Spec{BlockID: "coco-iam", Block: "coco-iam.example.com {\n  respond \"hi\"\n}"}
	content := Wrap(spec.BlockID, spec.Block)
	merged, changed := Reconcile(content, spec)
	if changed {
		t.Fatalf("Reconcile() changed = true, want false when the managed block already matches; got %q", merged)
	}
	if merged != content {
		t.Fatalf("Reconcile() = %q, want content unchanged %q", merged, content)
	}
}

func TestReconcile_ManagedBlockChanged_UpdatesInPlace(t *testing.T) {
	oldSpec := Spec{BlockID: "coco-iam", Block: "coco-iam.example.com {\n  reverse_proxy localhost:8080\n}"}
	newSpec := Spec{BlockID: "coco-iam", Block: "coco-iam.example.com {\n  reverse_proxy localhost:9090\n}"}
	content := "before.example.com { }\n\n" + Wrap(oldSpec.BlockID, oldSpec.Block) + "\nafter.example.com { }\n"

	merged, changed := Reconcile(content, newSpec)
	if !changed {
		t.Fatal("Reconcile() changed = false, want true when the managed block's content differs")
	}
	if strings.Contains(merged, "localhost:8080") {
		t.Fatalf("Reconcile() result still contains the old port: %q", merged)
	}
	if !strings.Contains(merged, "localhost:9090") {
		t.Fatalf("Reconcile() result missing the new port: %q", merged)
	}
	if !strings.Contains(merged, "before.example.com { }") || !strings.Contains(merged, "after.example.com { }") {
		t.Fatalf("Reconcile() disturbed unrelated surrounding content: %q", merged)
	}
}

func TestReconcile_UnmanagedBlockIdentical_LeavesItCompletelyUntouched(t *testing.T) {
	block := "coco-iam-api.t-digi.com {\n\treverse_proxy 0.0.0.0:2026\n}"
	content := "www.example.com { }\n\n" + block + "\n"
	spec := Spec{BlockID: "coco-iam-api", Block: block}

	merged, changed := Reconcile(content, spec)
	if changed {
		t.Fatalf("Reconcile() changed = true, want false for an already-correct unmanaged block; got %q", merged)
	}
	if merged != content {
		t.Fatalf("Reconcile() = %q, want content byte-for-byte unchanged %q", merged, content)
	}
	if strings.Contains(merged, "coco-deploy:") {
		t.Fatalf("Reconcile() wrapped an already-correct unmanaged block in a sentinel, want it left completely alone: %q", merged)
	}
}

func TestReconcile_UnmanagedBlockChanged_ReplacesInPlaceAndWraps(t *testing.T) {
	old := "coco-iam-api.t-digi.com {\n\treverse_proxy 0.0.0.0:8090\n}"
	newBlock := "coco-iam-api.t-digi.com {\n\treverse_proxy 0.0.0.0:2026\n}"
	content := "www.example.com { }\n\n" + old + "\n\nnext.example.com { }\n"
	spec := Spec{BlockID: "coco-iam-api", Block: newBlock}

	merged, changed := Reconcile(content, spec)
	if !changed {
		t.Fatal("Reconcile() changed = false, want true when the unmanaged block's content differs")
	}
	if strings.Contains(merged, "8090") {
		t.Fatalf("Reconcile() result still contains the old port: %q", merged)
	}
	if !Detect(merged, "coco-iam-api") {
		t.Fatalf("Reconcile() result should now be sentinel-wrapped: %q", merged)
	}
	if !strings.Contains(merged, "www.example.com { }") || !strings.Contains(merged, "next.example.com { }") {
		t.Fatalf("Reconcile() disturbed unrelated surrounding content: %q", merged)
	}
}

func TestReconcile_NeitherPresent_Appends(t *testing.T) {
	spec := Spec{BlockID: "coco-iam", Block: "coco-iam.example.com {\n  respond \"hi\"\n}"}
	content := "unrelated.example.com { }\n"

	merged, changed := Reconcile(content, spec)
	if !changed {
		t.Fatal("Reconcile() changed = false, want true when the site isn't present at all")
	}
	if !strings.HasPrefix(merged, "unrelated.example.com { }") {
		t.Fatalf("Reconcile() = %q, want existing content preserved at the start", merged)
	}
	if !Detect(merged, "coco-iam") {
		t.Fatalf("Reconcile() = %q, want the new block appended and sentinel-wrapped", merged)
	}
}
