package caddy

import (
	"context"
	"errors"
	"os"
	"strings"
	"sync"
	"testing"
	"time"
)

// fakeTransport records every call it receives and lets tests force
// per-method failures, mirroring enginetest.Engine's style. Safe for
// concurrent use, though Manager.Ensure never calls it concurrently
// itself.
type fakeTransport struct {
	mu sync.Mutex

	files map[string][]byte
	calls []string

	FailReadFile  error
	FailWriteFile error

	// FailRunSubstring/FailRun: Run fails with FailRun only when cmd
	// contains FailRunSubstring — lets a test fail specifically the
	// validate command or the reload command without the other.
	FailRunSubstring string
	FailRun          error
}

func newFakeTransport(initial map[string]string) *fakeTransport {
	files := make(map[string][]byte, len(initial))
	for path, content := range initial {
		files[path] = []byte(content)
	}
	return &fakeTransport{files: files}
}

func (f *fakeTransport) ReadFile(_ context.Context, path string) ([]byte, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, "ReadFile:"+path)
	if f.FailReadFile != nil {
		return nil, f.FailReadFile
	}
	data, ok := f.files[path]
	if !ok {
		return nil, &os.PathError{Op: "open", Path: path, Err: os.ErrNotExist}
	}
	return data, nil
}

func (f *fakeTransport) WriteFile(_ context.Context, path string, data []byte, _ os.FileMode) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, "WriteFile:"+path)
	if f.FailWriteFile != nil {
		return f.FailWriteFile
	}
	cp := make([]byte, len(data))
	copy(cp, data)
	f.files[path] = cp
	return nil
}

func (f *fakeTransport) Run(_ context.Context, cmd string) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, "Run:"+cmd)
	if f.FailRun != nil && (f.FailRunSubstring == "" || strings.Contains(cmd, f.FailRunSubstring)) {
		return "", f.FailRun
	}
	return "", nil
}

func (f *fakeTransport) fileContent(path string) (string, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	data, ok := f.files[path]
	return string(data), ok
}

func (f *fakeTransport) callsCopy() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]string, len(f.calls))
	copy(out, f.calls)
	return out
}

func testSpec() Spec {
	return Spec{
		RemotePath: "/etc/caddy/Caddyfile",
		BlockID:    "coco-iam",
		Block:      "coco-iam.example.com {\n  reverse_proxy localhost:2026\n}",
	}
}

func fixedNow() time.Time { return time.Unix(1234567890, 0) }

func TestEnsure_AbsentBlock_AppendsValidatesAndReloads(t *testing.T) {
	tr := newFakeTransport(nil)
	m := &Manager{Now: fixedNow}
	spec := testSpec()

	if err := m.Ensure(context.Background(), tr, spec); err != nil {
		t.Fatalf("Ensure() error = %v, want nil", err)
	}

	content, ok := tr.fileContent(spec.RemotePath)
	if !ok {
		t.Fatal("expected the remote file to have been written")
	}
	if !Detect(content, spec.BlockID) {
		t.Fatalf("written content = %q, want it to contain the managed block", content)
	}

	calls := tr.callsCopy()
	wantOrder := []string{
		"ReadFile:/etc/caddy/Caddyfile",
		"WriteFile:/etc/caddy/Caddyfile",
		"Run:caddy validate --config '/etc/caddy/Caddyfile'",
		"Run:systemctl reload caddy",
	}
	if len(calls) != len(wantOrder) {
		t.Fatalf("calls = %v, want exactly %v (no backup expected for a fresh/missing file)", calls, wantOrder)
	}
	for i, want := range wantOrder {
		if calls[i] != want {
			t.Fatalf("calls[%d] = %q, want %q (full transcript: %v)", i, calls[i], want, calls)
		}
	}
}

func TestEnsure_ExistingNonEmptyFile_BacksUpBeforeAppending(t *testing.T) {
	original := "some-other-site.example.com {\n  respond \"hello\"\n}"
	tr := newFakeTransport(map[string]string{"/etc/caddy/Caddyfile": original})
	m := &Manager{Now: fixedNow}
	spec := testSpec()

	if err := m.Ensure(context.Background(), tr, spec); err != nil {
		t.Fatalf("Ensure() error = %v, want nil", err)
	}

	backupPath := "/etc/caddy/Caddyfile.bak.1234567890"
	backup, ok := tr.fileContent(backupPath)
	if !ok {
		t.Fatalf("expected a backup at %s", backupPath)
	}
	if backup != original {
		t.Fatalf("backup content = %q, want the original content %q untouched", backup, original)
	}

	final, _ := tr.fileContent(spec.RemotePath)
	if !strings.HasPrefix(final, original) {
		t.Fatalf("final content = %q, want it to start with the original untouched content", final)
	}
	if !Detect(final, spec.BlockID) {
		t.Fatalf("final content = %q, want it to also contain the new managed block", final)
	}
}

func TestEnsure_BlockAlreadyPresent_IsANoOp(t *testing.T) {
	spec := testSpec()
	existing := "unrelated.example.com { }\n\n" + Wrap(spec.BlockID, spec.Block)
	tr := newFakeTransport(map[string]string{spec.RemotePath: existing})
	m := &Manager{Now: fixedNow}

	if err := m.Ensure(context.Background(), tr, spec); err != nil {
		t.Fatalf("Ensure() error = %v, want nil", err)
	}

	calls := tr.callsCopy()
	if len(calls) != 1 || calls[0] != "ReadFile:"+spec.RemotePath {
		t.Fatalf("calls = %v, want exactly one ReadFile and nothing else (no write, no validate, no reload)", calls)
	}

	final, _ := tr.fileContent(spec.RemotePath)
	if final != existing {
		t.Fatalf("file content changed = %q, want it byte-for-byte unchanged: %q", final, existing)
	}
}

func TestEnsure_ValidateFailure_RestoresBackupAndNeverReloads(t *testing.T) {
	original := "some-other-site.example.com { }"
	tr := newFakeTransport(map[string]string{"/etc/caddy/Caddyfile": original})
	tr.FailRunSubstring = "caddy validate"
	tr.FailRun = errors.New("invalid Caddyfile syntax")
	m := &Manager{Now: fixedNow}
	spec := testSpec()

	err := m.Ensure(context.Background(), tr, spec)
	if err == nil {
		t.Fatal("Ensure() error = nil, want an error when validate fails")
	}

	final, _ := tr.fileContent(spec.RemotePath)
	if final != original {
		t.Fatalf("file content after a failed validate = %q, want it restored to the original %q", final, original)
	}

	for _, c := range tr.callsCopy() {
		if strings.HasPrefix(c, "Run:systemctl reload") {
			t.Fatalf("reload command was run after a validate failure — transcript: %v", tr.callsCopy())
		}
	}
}

func TestEnsure_ReloadFailure_ReturnsErrorButLeavesTheValidatedContentInPlace(t *testing.T) {
	tr := newFakeTransport(nil)
	tr.FailRunSubstring = "systemctl reload"
	tr.FailRun = errors.New("unit not found")
	m := &Manager{Now: fixedNow}
	spec := testSpec()

	err := m.Ensure(context.Background(), tr, spec)
	if err == nil {
		t.Fatal("Ensure() error = nil, want an error when the reload command fails")
	}

	final, ok := tr.fileContent(spec.RemotePath)
	if !ok || !Detect(final, spec.BlockID) {
		t.Fatalf("expected the already-validated content to remain in place after a reload failure, got %q", final)
	}
}

func TestEnsure_ReadFileErrorOtherThanNotExist_Propagates(t *testing.T) {
	tr := newFakeTransport(nil)
	tr.FailReadFile = errors.New("permission denied")
	m := &Manager{Now: fixedNow}

	err := m.Ensure(context.Background(), tr, testSpec())
	if err == nil {
		t.Fatal("Ensure() error = nil, want a real read error to propagate rather than being treated as a missing file")
	}

	if len(tr.callsCopy()) != 1 {
		t.Fatalf("calls = %v, want only the failed ReadFile — no writes should be attempted", tr.callsCopy())
	}
}

func TestEnsure_UnmanagedBlockAlreadyPresentAndIdentical_IsANoOp(t *testing.T) {
	// Mirrors the real production incident: coco-iam-api.t-digi.com
	// was already hand-configured on the host, never sentinel-wrapped
	// — Ensure must recognize it as already-correct and do nothing at
	// all, not append a duplicate that breaks `caddy validate`.
	spec := testSpec()
	existing := "unrelated.example.com { }\n\n" + spec.Block + "\n"
	tr := newFakeTransport(map[string]string{spec.RemotePath: existing})
	m := &Manager{Now: fixedNow}

	if err := m.Ensure(context.Background(), tr, spec); err != nil {
		t.Fatalf("Ensure() error = %v, want nil", err)
	}

	calls := tr.callsCopy()
	if len(calls) != 1 || calls[0] != "ReadFile:"+spec.RemotePath {
		t.Fatalf("calls = %v, want exactly one ReadFile and nothing else (no write, no validate, no reload)", calls)
	}

	final, _ := tr.fileContent(spec.RemotePath)
	if final != existing {
		t.Fatalf("file content changed = %q, want it byte-for-byte unchanged: %q", final, existing)
	}
	if Detect(final, spec.BlockID) {
		t.Fatal("an already-correct unmanaged block should not be wrapped in a sentinel just for being confirmed correct")
	}
}

func TestEnsure_UnmanagedBlockPresentButChanged_UpdatesInPlace(t *testing.T) {
	spec := testSpec() // address: coco-iam.example.com, wants localhost:2026
	oldBlock := "coco-iam.example.com {\n  reverse_proxy localhost:8080\n}"
	original := "before.example.com { }\n\n" + oldBlock + "\n\nafter.example.com { }\n"
	tr := newFakeTransport(map[string]string{spec.RemotePath: original})
	m := &Manager{Now: fixedNow}

	if err := m.Ensure(context.Background(), tr, spec); err != nil {
		t.Fatalf("Ensure() error = %v, want nil", err)
	}

	final, _ := tr.fileContent(spec.RemotePath)
	if strings.Contains(final, "8080") {
		t.Fatalf("final content still has the old port: %q", final)
	}
	if !strings.Contains(final, "2026") {
		t.Fatalf("final content missing the new port: %q", final)
	}
	if !Detect(final, spec.BlockID) {
		t.Fatalf("updated block should now be sentinel-wrapped: %q", final)
	}
	if !strings.Contains(final, "before.example.com { }") || !strings.Contains(final, "after.example.com { }") {
		t.Fatalf("update disturbed unrelated surrounding content: %q", final)
	}

	backupPath := "/etc/caddy/Caddyfile.bak.1234567890"
	backup, ok := tr.fileContent(backupPath)
	if !ok || backup != original {
		t.Fatalf("expected a backup at %s matching the original content, got ok=%v backup=%q", backupPath, ok, backup)
	}

	calls := tr.callsCopy()
	wantOrder := []string{
		"ReadFile:" + spec.RemotePath,
		"WriteFile:" + backupPath,
		"WriteFile:" + spec.RemotePath,
		"Run:caddy validate --config '" + spec.RemotePath + "'",
		"Run:systemctl reload caddy",
	}
	if len(calls) != len(wantOrder) {
		t.Fatalf("calls = %v, want exactly %v", calls, wantOrder)
	}
	for i, want := range wantOrder {
		if calls[i] != want {
			t.Fatalf("calls[%d] = %q, want %q (full transcript: %v)", i, calls[i], want, calls)
		}
	}
}

func TestEnsure_ManagedBlockPresentButChanged_UpdatesInPlace(t *testing.T) {
	oldSpec := testSpec()
	oldSpec.Block = "coco-iam.example.com {\n  reverse_proxy localhost:8080\n}"
	original := "before.example.com { }\n\n" + Wrap(oldSpec.BlockID, oldSpec.Block) + "\nafter.example.com { }\n"
	tr := newFakeTransport(map[string]string{oldSpec.RemotePath: original})
	m := &Manager{Now: fixedNow}

	newSpec := testSpec() // same block_id, Block now wants localhost:2026
	if err := m.Ensure(context.Background(), tr, newSpec); err != nil {
		t.Fatalf("Ensure() error = %v, want nil", err)
	}

	final, _ := tr.fileContent(newSpec.RemotePath)
	if strings.Contains(final, "8080") {
		t.Fatalf("final content still has the old port: %q", final)
	}
	if !Detect(final, newSpec.BlockID) {
		t.Fatalf("updated block should remain sentinel-wrapped: %q", final)
	}
	if !strings.Contains(final, "before.example.com { }") || !strings.Contains(final, "after.example.com { }") {
		t.Fatalf("update disturbed unrelated surrounding content: %q", final)
	}
}

func TestEnsure_ValidateFailureOnRawBlockUpdate_RestoresOriginal(t *testing.T) {
	spec := testSpec()
	oldBlock := "coco-iam.example.com {\n  reverse_proxy localhost:8080\n}"
	original := "before.example.com { }\n\n" + oldBlock + "\n"
	tr := newFakeTransport(map[string]string{spec.RemotePath: original})
	tr.FailRunSubstring = "caddy validate"
	tr.FailRun = errors.New("invalid Caddyfile syntax")
	m := &Manager{Now: fixedNow}

	if err := m.Ensure(context.Background(), tr, spec); err == nil {
		t.Fatal("Ensure() error = nil, want an error when validate fails")
	}

	final, _ := tr.fileContent(spec.RemotePath)
	if final != original {
		t.Fatalf("file content after a failed validate = %q, want it restored to the original %q", final, original)
	}
}

func TestEnsure_InvalidSpec_ReturnsErrorWithoutTouchingTransport(t *testing.T) {
	tr := newFakeTransport(nil)
	m := &Manager{Now: fixedNow}
	spec := testSpec()
	spec.BlockID = ""

	if err := m.Ensure(context.Background(), tr, spec); err == nil {
		t.Fatal("Ensure() error = nil, want an error for an invalid spec")
	}
	if calls := tr.callsCopy(); len(calls) != 0 {
		t.Fatalf("calls = %v, want zero transport calls for a spec that fails validation", calls)
	}
}
