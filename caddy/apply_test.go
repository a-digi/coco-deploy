package caddy

import (
	"context"
	"errors"
	"strings"
	"testing"
)

const caddyfile = "/etc/caddy/Caddyfile"

func siteSpec(name string) Spec {
	return Spec{RemotePath: caddyfile, BlockID: name, Block: name + ".example.com {\n  respond ok\n}"}
}

// removingTransport also carries out "rm -f" and can refuse a file
// that contains rejected, like "caddy validate" does.
type removingTransport struct {
	*fakeTransport
	rejected string
}

func (r *removingTransport) Run(ctx context.Context, cmd string) (string, error) {
	out, err := r.fakeTransport.Run(ctx, cmd)
	if err != nil {
		return out, err
	}
	if path, ok := strings.CutPrefix(cmd, "rm -f '"); ok {
		delete(r.files, strings.TrimSuffix(path, "'"))
	}
	if strings.HasPrefix(cmd, "caddy validate") && r.rejected != "" {
		if content, _ := r.fileContent(caddyfile); strings.Contains(content, r.rejected) {
			return "", errors.New("invalid Caddyfile syntax")
		}
	}
	return out, nil
}

func reloads(tr *fakeTransport) int {
	n := 0
	for _, c := range tr.callsCopy() {
		if c == "Run:systemctl reload caddy" {
			n++
		}
	}
	return n
}

func TestEnsure_ValidateFailureWithoutAPreviousFile_RemovesTheNewFile(t *testing.T) {
	tr := &removingTransport{fakeTransport: newFakeTransport(nil), rejected: "broken"}

	if err := (&Manager{Now: fixedNow}).Ensure(context.Background(), tr, siteSpec("broken")); err == nil {
		t.Fatal("want an error when validate fails")
	}
	if content, exists := tr.fileContent(caddyfile); exists {
		t.Errorf("the file did not exist before and should be gone, got %q", content)
	}
}

func TestApply_SecondBlockFails_TakesTheFirstOneBackToo(t *testing.T) {
	original := "other.example.com { }\n"
	tr := &removingTransport{fakeTransport: newFakeTransport(map[string]string{caddyfile: original}), rejected: "broken"}

	_, err := (&Manager{Now: fixedNow}).Apply(context.Background(), tr, []Spec{siteSpec("pages"), siteSpec("broken")})
	if err == nil || !strings.Contains(err.Error(), "block[1] (broken)") {
		t.Fatalf("error = %v, want it to name the failed block", err)
	}
	if content, _ := tr.fileContent(caddyfile); content != original {
		t.Errorf("content = %q, want the original", content)
	}
	if got := reloads(tr.fakeTransport); got != 2 {
		t.Errorf("reloads = %d, want 2: one for the first block, one for going back", got)
	}
}

func TestApply_ReloadFails_TheFileHasItsPreviousContentAgain(t *testing.T) {
	original := "other.example.com { }\n"
	tr := newFakeTransport(map[string]string{caddyfile: original})
	tr.FailRunSubstring, tr.FailRun = "systemctl reload", errors.New("caddy.service is not active")

	if _, err := (&Manager{Now: fixedNow}).Apply(context.Background(), tr, []Spec{siteSpec("pages")}); err == nil {
		t.Fatal("want an error when the reload fails")
	}
	if content, _ := tr.fileContent(caddyfile); content != original {
		t.Errorf("content = %q, want the original", content)
	}
}

func TestUndo(t *testing.T) {
	original := "other.example.com { }\n"
	tests := map[string]struct {
		before     map[string]string
		edit       string
		want       string
		wantExists bool
		wantErr    bool
	}{
		"restores the previous file":          {before: map[string]string{caddyfile: original}, want: original, wantExists: true},
		"removes a file that is new":          {},
		"never overwrites a foreign change":   {before: map[string]string{caddyfile: original}, edit: "by hand", want: "by hand", wantExists: true, wantErr: true},
		"does nothing if nothing was changed": {before: map[string]string{caddyfile: siteSpec("pages").Block}, want: siteSpec("pages").Block, wantExists: true},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			tr := &removingTransport{fakeTransport: newFakeTransport(tc.before)}
			applied, err := (&Manager{Now: fixedNow}).Apply(context.Background(), tr, []Spec{siteSpec("pages")})
			if err != nil {
				t.Fatalf("Apply: %v", err)
			}
			if tc.edit != "" {
				tr.files[caddyfile] = []byte(tc.edit)
			}
			if err := applied.Undo(context.Background()); (err != nil) != tc.wantErr {
				t.Errorf("Undo error = %v, want error: %v", err, tc.wantErr)
			}
			if content, exists := tr.fileContent(caddyfile); content != tc.want || exists != tc.wantExists {
				t.Errorf("content = %q (exists %v), want %q (exists %v)", content, exists, tc.want, tc.wantExists)
			}
		})
	}
}
