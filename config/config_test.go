package config

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"

	"github.com/a-digi/coco-deploy/engine"
)

type stubEngine struct{ block *yaml.Node }

func (s *stubEngine) Name() string                                              { return "stub" }
func (s *stubEngine) Preflight(_ context.Context, _ engine.Release) error       { return nil }
func (s *stubEngine) UploadArtifacts(_ context.Context, _ engine.Release) error { return nil }
func (s *stubEngine) RenderEnv(_ context.Context, _ engine.Release) error       { return nil }
func (s *stubEngine) StartProcesses(_ context.Context, _ engine.Release) error  { return nil }
func (s *stubEngine) HealthCheck(_ context.Context, _ engine.Release) error     { return nil }
func (s *stubEngine) Rollback(_ context.Context, _ engine.Release) error        { return nil }
func (s *stubEngine) Status(_ context.Context) (engine.StatusReport, error) {
	return engine.StatusReport{Engine: "stub"}, nil
}
func (s *stubEngine) Close() error { return nil }

func init() {
	engine.Register("stub", func(raw *yaml.Node, _ engine.BuildContext) (engine.Engine, error) {
		return &stubEngine{block: raw}, nil
	})
}

func writeTemp(t *testing.T, name, body string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatalf("write: %v", err)
	}
	return path
}

const validYAML = `
engine: stub

stub:
  free_form: anything

release:
  name: coco-iam
  version: 0.0.1

artifacts:
  - name: backend-binary
    type: binary
    source: ./bin/coco-iam
    target: bin/coco-iam
    mode: "0755"
  - name: frontend-bundle
    type: directory
    source: ./web
    target: web

processes:
  - name: coco-iam
    restart: stop-start

env:
  COCO_IAM_PUBLIC_BASE_URL: https://iam.example.com
  COCO_IAM_LITERAL_THING: literal:hello

health_check:
  url: https://iam.example.com/healthz
  expect_status: 200
  timeout: 30s
  interval: 1s

hooks:
  pre_deploy: ["true"]
  post_deploy: []
`

func TestLoad_Valid(t *testing.T) {
	path := writeTemp(t, "deploy.yaml", validYAML)
	f, err := Load(path)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if f.EngineName != "stub" {
		t.Errorf("engine: %q", f.EngineName)
	}
	if f.Release.Name != "coco-iam" || f.Release.Version != "0.0.1" {
		t.Errorf("release: %+v", f.Release)
	}
	if len(f.Artifacts) != 2 {
		t.Errorf("artifacts: want 2, got %d", len(f.Artifacts))
	}
}

func TestLoad_RejectsMissingEngine(t *testing.T) {
	path := writeTemp(t, "bad.yaml", `release: { name: x, version: y }`+"\nartifacts: [{name: a, type: binary, source: x, target: y}]")
	_, err := Load(path)
	if err == nil || !strings.Contains(err.Error(), "engine") {
		t.Fatalf("want engine-required error, got %v", err)
	}
}

func TestLoad_RejectsMissingEngineBlock(t *testing.T) {
	path := writeTemp(t, "bad.yaml", `engine: ssh
release: { name: x, version: y }
artifacts: [{name: a, type: binary, source: x, target: y}]`)
	_, err := Load(path)
	if err == nil || !strings.Contains(err.Error(), "ssh") {
		t.Fatalf("want missing-block error, got %v", err)
	}
}

func TestLoad_RejectsBadType(t *testing.T) {
	path := writeTemp(t, "bad.yaml", `engine: stub
stub: {}
release: { name: x, version: y }
artifacts: [{name: a, type: blob, source: x, target: y}]`)
	_, err := Load(path)
	if err == nil || !strings.Contains(err.Error(), "type") {
		t.Fatalf("want type error, got %v", err)
	}
}

func TestLoad_RejectsDuplicateArtifactName(t *testing.T) {
	path := writeTemp(t, "bad.yaml", `engine: stub
stub: {}
release: { name: x, version: y }
artifacts:
  - {name: a, type: binary, source: x, target: y}
  - {name: a, type: binary, source: x, target: z}`)
	_, err := Load(path)
	if err == nil || !strings.Contains(err.Error(), "duplicate") {
		t.Fatalf("want duplicate error, got %v", err)
	}
}

func TestLoad_RejectsBadHealthURL(t *testing.T) {
	path := writeTemp(t, "bad.yaml", `engine: stub
stub: {}
release: { name: x, version: y }
artifacts: [{name: a, type: binary, source: x, target: y}]
health_check: { url: "ftp://x" }`)
	_, err := Load(path)
	if err == nil || !strings.Contains(err.Error(), "http") {
		t.Fatalf("want http(s) error, got %v", err)
	}
}

func TestBuild_ResolvesEnvAndArtifactPaths(t *testing.T) {
	dir := t.TempDir()
	yamlPath := filepath.Join(dir, "deploy.yaml")
	if err := os.WriteFile(yamlPath, []byte(validYAML), 0o644); err != nil {
		t.Fatalf("write: %v", err)
	}
	f, err := Load(yamlPath)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	eng, rel, err := f.Build("20260424T120000Z-abc123")
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	if eng.Name() != "stub" {
		t.Errorf("engine: %q", eng.Name())
	}
	want := filepath.Join(dir, "bin/coco-iam")
	if rel.Artifacts[0].Source != want {
		t.Errorf("artifact source: got %q want %q", rel.Artifacts[0].Source, want)
	}
	if rel.Env["COCO_IAM_LITERAL_THING"] != "hello" {
		t.Errorf("literal: prefix not stripped: %q", rel.Env["COCO_IAM_LITERAL_THING"])
	}
	if rel.HealthCheck.TimeoutMS != 30_000 {
		t.Errorf("timeout: %d", rel.HealthCheck.TimeoutMS)
	}
	if rel.HealthCheck.IntervalMS != 1_000 {
		t.Errorf("interval: %d", rel.HealthCheck.IntervalMS)
	}
	if rel.HealthCheck.ExpectStatus != 200 {
		t.Errorf("expect_status default: %d", rel.HealthCheck.ExpectStatus)
	}
}

func TestLoad_AcceptsAndDefaultsCaddyBlock(t *testing.T) {
	path := writeTemp(t, "deploy.yaml", validYAML+`
caddy:
  - remote_path: /etc/caddy/Caddyfile
    block_id: coco-iam
    block: |
      coco-iam.example.com {
        reverse_proxy localhost:2026
      }
`)
	f, err := Load(path)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if len(f.Caddy) != 1 {
		t.Fatalf("caddy: want 1 entry, got %d", len(f.Caddy))
	}
	if f.Caddy[0].RemotePath != "/etc/caddy/Caddyfile" || f.Caddy[0].BlockID != "coco-iam" {
		t.Errorf("caddy[0]: %+v", f.Caddy[0])
	}
	if f.Caddy[0].ReloadCommand != "systemctl reload caddy" {
		t.Errorf("caddy[0].ReloadCommand default not applied: %q", f.Caddy[0].ReloadCommand)
	}
}

func TestLoad_OmittedCaddyBlockIsEmptyNotAnError(t *testing.T) {
	path := writeTemp(t, "deploy.yaml", validYAML)
	f, err := Load(path)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if len(f.Caddy) != 0 {
		t.Errorf("caddy: want 0 entries when the block is omitted, got %d", len(f.Caddy))
	}
}

func TestLoad_CaddyServer(t *testing.T) {
	tests := map[string]struct {
		section string
		want    string
		wantErr string
	}{
		"left out":           {},
		"with a version":     {section: "caddy_server:\n  version: \"2.11.9\"\n", want: "2.11.9"},
		"without a version":  {section: "caddy_server: {}\n", wantErr: "caddy_server"},
		"empty":              {section: "caddy_server:\n", wantErr: "caddy_server is empty"},
		"incomplete version": {section: "caddy_server:\n  version: \"2\"\n", wantErr: "complete number"},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			f, err := Load(writeTemp(t, "deploy.yaml", validYAML+"\n"+tc.section))
			if tc.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
					t.Fatalf("error = %v, want %q", err, tc.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("Load: %v", err)
			}
			if (f.CaddyServer == nil) != (tc.want == "") || (f.CaddyServer != nil && f.CaddyServer.Version != tc.want) {
				t.Errorf("caddy_server = %+v, want version %q", f.CaddyServer, tc.want)
			}
		})
	}
}

func TestLoad_RejectsInvalidCaddyEntry(t *testing.T) {
	path := writeTemp(t, "deploy.yaml", validYAML+`
caddy:
  - remote_path: /etc/caddy/Caddyfile
    block_id: ""
    block: "coco-iam.example.com { }"
`)
	_, err := Load(path)
	if err == nil || !strings.Contains(err.Error(), "caddy[0]") {
		t.Fatalf("want a caddy[0]-qualified error, got %v", err)
	}
}

func TestLoad_RejectsDuplicateCaddyBlockID(t *testing.T) {
	path := writeTemp(t, "deploy.yaml", validYAML+`
caddy:
  - remote_path: /etc/caddy/Caddyfile
    block_id: coco-iam
    block: "a { }"
  - remote_path: /etc/caddy/Caddyfile
    block_id: coco-iam
    block: "b { }"
`)
	_, err := Load(path)
	if err == nil || !strings.Contains(err.Error(), "duplicate caddy block_id") {
		t.Fatalf("want a duplicate block_id error, got %v", err)
	}
}

func TestParseOctalMode(t *testing.T) {
	cases := []struct {
		in   string
		want uint32
	}{
		{"", 0o644},
		{"0755", 0o755},
		{"0o755", 0o755},
		{"755", 0o755},
	}
	for _, c := range cases {
		got, err := parseOctalMode(c.in)
		if err != nil {
			t.Fatalf("parse %q: %v", c.in, err)
		}
		if uint32(got) != c.want {
			t.Errorf("parse %q: got %o want %o", c.in, got, c.want)
		}
	}
	if _, err := parseOctalMode("9xyz"); err == nil {
		t.Error("invalid mode should error")
	}
}
