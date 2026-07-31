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
