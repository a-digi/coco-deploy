package ssh

import (
	"archive/tar"
	"bytes"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestRenderEnvFile_SortedAndQuoted(t *testing.T) {
	got := string(renderEnvFile(map[string]string{
		"B": "two",
		"A": "one",
		"C": "has spaces",
		"D": "it's tricky",
	}))
	wantLines := []string{
		`A='one'`,
		`B='two'`,
		`C='has spaces'`,
		`D='it'\''s tricky'`,
	}
	for _, line := range wantLines {
		if !strings.Contains(got, line+"\n") {
			t.Errorf("missing line %q in output:\n%s", line, got)
		}
	}
	if !strings.HasSuffix(got, "\n") {
		t.Error("env file not newline-terminated")
	}
}

func TestShellQuote_EscapesSingleQuotes(t *testing.T) {
	cases := map[string]string{
		"plain":        `'plain'`,
		"two words":    `'two words'`,
		"it's":         `'it'\''s'`,
		"/etc/systemd": `'/etc/systemd'`,
		"":             `''`,
		"a'b'c":        `'a'\''b'\''c'`,
	}
	for in, want := range cases {
		if got := shellQuote(in); got != want {
			t.Errorf("shellQuote(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestStreamTar_PreservesStructureAndModes(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "a.txt"), []byte("A"), 0o644); err != nil {
		t.Fatalf("write a: %v", err)
	}
	if err := os.MkdirAll(filepath.Join(dir, "sub"), 0o755); err != nil {
		t.Fatalf("mkdir sub: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, "sub", "b.sh"), []byte("#!/bin/sh"), 0o755); err != nil {
		t.Fatalf("write b: %v", err)
	}

	var buf bytes.Buffer
	if err := streamTar(dir, &buf); err != nil {
		t.Fatalf("streamTar: %v", err)
	}

	tr := tar.NewReader(&buf)
	found := map[string]struct {
		mode os.FileMode
		body string
	}{}
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatalf("tar next: %v", err)
		}
		if hdr.Typeflag != tar.TypeReg {
			continue
		}
		body, _ := io.ReadAll(tr)
		found[hdr.Name] = struct {
			mode os.FileMode
			body string
		}{mode: os.FileMode(hdr.Mode), body: string(body)}
	}

	a, ok := found["a.txt"]
	if !ok {
		t.Fatal("a.txt missing from tar")
	}
	if a.body != "A" || a.mode&0o777 != 0o644 {
		t.Errorf("a.txt: mode=%o body=%q", a.mode, a.body)
	}
	b, ok := found["sub/b.sh"]
	if !ok {
		t.Fatal("sub/b.sh missing from tar")
	}
	if b.body != "#!/bin/sh" || b.mode&0o777 != 0o755 {
		t.Errorf("sub/b.sh: mode=%o body=%q", b.mode, b.body)
	}
}
