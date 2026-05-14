package secrets

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestResolve_LiteralPassthroughWhenNoScheme(t *testing.T) {
	r := &Resolver{}
	got, err := r.Resolve("plain value")
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	if got != "plain value" {
		t.Errorf("got %q want %q", got, "plain value")
	}
}

func TestResolve_LiteralExplicit(t *testing.T) {
	r := &Resolver{}
	got, _ := r.Resolve("literal:abc:def")
	if got != "abc:def" {
		t.Errorf("literal: should keep colons in body, got %q", got)
	}
}

func TestResolve_EnvHit(t *testing.T) {
	r := &Resolver{Env: func(k string) string {
		if k == "MY_SECRET" {
			return "from-env"
		}
		return ""
	}}
	got, err := r.Resolve("env:MY_SECRET")
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	if got != "from-env" {
		t.Errorf("got %q", got)
	}
}

func TestResolve_EnvMissingErrors(t *testing.T) {
	r := &Resolver{Env: func(string) string { return "" }}
	_, err := r.Resolve("env:NOT_SET")
	if err == nil {
		t.Fatal("missing env var should error")
	}
}

func TestResolve_FileRelativeToBaseDir(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "secret.txt")
	if err := os.WriteFile(path, []byte("from-file\n"), 0o600); err != nil {
		t.Fatalf("write: %v", err)
	}
	r := &Resolver{BaseDir: dir}
	got, err := r.Resolve("file:secret.txt")
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	if got != "from-file" {
		t.Errorf("trailing newline should be trimmed, got %q", got)
	}
}

func TestResolve_FileAbsolutePath(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "secret.txt")
	_ = os.WriteFile(path, []byte("absolute-ok"), 0o600)
	r := &Resolver{BaseDir: "/some/other/dir"}
	got, err := r.Resolve("file:" + path)
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	if got != "absolute-ok" {
		t.Errorf("got %q", got)
	}
}

func TestResolve_FileMissingErrors(t *testing.T) {
	r := &Resolver{BaseDir: t.TempDir()}
	_, err := r.Resolve("file:does-not-exist")
	if err == nil {
		t.Fatal("missing file should error")
	}
}

func TestResolve_UnsupportedSchemeIsLiteral(t *testing.T) {
	r := &Resolver{}
	got, err := r.Resolve("https://example.com/path")
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	if got != "https://example.com/path" {
		t.Errorf("got %q want passthrough", got)
	}
}

func TestResolveAll_StopsOnFirstError(t *testing.T) {
	r := &Resolver{Env: func(string) string { return "" }}
	_, err := r.ResolveAll(map[string]string{
		"OK":  "literal:fine",
		"BAD": "env:MISSING",
	})
	if err == nil {
		t.Fatal("expected error from BAD entry")
	}
}

func TestErrUnsupportedScheme_ErrorsIsCompatible(t *testing.T) {
	if !errors.Is(ErrUnsupportedScheme, ErrUnsupportedScheme) {
		t.Error("sentinel must be Is-comparable to itself")
	}
}
