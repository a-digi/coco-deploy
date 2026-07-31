package runner

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"

	"github.com/a-digi/coco-deploy/caddy"
	"github.com/a-digi/coco-deploy/engine"
	"github.com/a-digi/coco-deploy/enginetest"
)

// engineWithCaddy wraps enginetest.Engine to additionally implement
// caddyTransportProvider — enginetest.Engine itself deliberately
// doesn't, so tests can also exercise the "engine doesn't support
// caddy:" error path using the plain mock directly.
type engineWithCaddy struct {
	*enginetest.Engine
	transport    caddy.Transport
	transportErr error
}

func (e *engineWithCaddy) CaddyTransport() (caddy.Transport, error) {
	return e.transport, e.transportErr
}

// stubTransport is a minimal, runner-test-only caddy.Transport — just
// enough to drive Manager.Ensure end-to-end. caddy.Manager's own
// fault-injection/edge-case coverage lives in caddy/manager_test.go;
// this only needs to prove the runner wires things up correctly.
type stubTransport struct {
	files   map[string][]byte
	failRun error
}

func (s *stubTransport) ReadFile(_ context.Context, path string) ([]byte, error) {
	data, ok := s.files[path]
	if !ok {
		return nil, &os.PathError{Op: "open", Path: path, Err: os.ErrNotExist}
	}
	return data, nil
}

func (s *stubTransport) WriteFile(_ context.Context, path string, data []byte, _ os.FileMode) error {
	if s.files == nil {
		s.files = map[string][]byte{}
	}
	s.files[path] = append([]byte{}, data...)
	return nil
}

func (s *stubTransport) Run(_ context.Context, _ string) (string, error) {
	return "", s.failRun
}

func caddySpec() caddy.Spec {
	return caddy.Spec{
		RemotePath: "/etc/caddy/Caddyfile",
		BlockID:    "coco-iam",
		Block:      "coco-iam.example.com { reverse_proxy localhost:2026 }",
	}
}

func baseRelease() engine.Release {
	return engine.Release{
		Name:         "coco-iam",
		Version:      "1.2.3",
		VersionStamp: "20260424T120000Z-abc123",
		Artifacts: []engine.Artifact{
			{Name: "bin", Kind: engine.KindBinary, Source: "/local/bin", Target: "bin/app"},
		},
		Processes: []engine.Process{
			{Name: "app", Restart: engine.RestartStopStart},
		},
		Env: map[string]string{"FOO": "bar"},
		HealthCheck: engine.HealthCheck{
			URL:          "http://localhost/healthz",
			ExpectStatus: 200,
		},
	}
}

func TestDeploy_HappyPath(t *testing.T) {
	eng := &enginetest.Engine{}
	var hookCalls []string
	r := &Runner{
		Engine: eng,
		ExecHook: func(_ context.Context, cmd string) error {
			hookCalls = append(hookCalls, cmd)
			return nil
		},
	}
	rel := baseRelease()
	rel.Hooks.PreDeploy = []string{"echo pre"}
	rel.Hooks.PostDeploy = []string{"echo post-1", "echo post-2"}

	if err := r.Deploy(context.Background(), rel); err != nil {
		t.Fatalf("Deploy: %v", err)
	}

	want := []string{"Preflight", "UploadArtifacts", "RenderEnv", "StartProcesses", "HealthCheck"}
	if got := eng.CallsCopy(); !equal(got, want) {
		t.Errorf("engine calls: got %v want %v", got, want)
	}
	if len(hookCalls) != 3 || hookCalls[0] != "echo pre" || hookCalls[1] != "echo post-1" || hookCalls[2] != "echo post-2" {
		t.Errorf("hook calls: %v", hookCalls)
	}
}

func TestDeploy_SkipsHealthCheckWhenURLEmpty(t *testing.T) {
	eng := &enginetest.Engine{}
	r := &Runner{Engine: eng}
	rel := baseRelease()
	rel.HealthCheck.URL = ""

	if err := r.Deploy(context.Background(), rel); err != nil {
		t.Fatalf("Deploy: %v", err)
	}
	for _, c := range eng.CallsCopy() {
		if c == "HealthCheck" {
			t.Errorf("HealthCheck called despite empty URL")
		}
	}
}

func TestDeploy_PreflightFailureSkipsEverythingAfter(t *testing.T) {
	eng := &enginetest.Engine{FailPreflight: errors.New("boom")}
	r := &Runner{Engine: eng}

	err := r.Deploy(context.Background(), baseRelease())
	if err == nil || !strings.Contains(err.Error(), "preflight") {
		t.Fatalf("want preflight error, got %v", err)
	}
	want := []string{"Preflight"}
	if got := eng.CallsCopy(); !equal(got, want) {
		t.Errorf("preflight failure leaked subsequent calls: %v", got)
	}
}

func TestDeploy_UploadFailureTriggersRollback(t *testing.T) {
	eng := &enginetest.Engine{FailUploadArtifacts: errors.New("sftp down")}
	r := &Runner{Engine: eng}

	err := r.Deploy(context.Background(), baseRelease())
	if err == nil || !strings.Contains(err.Error(), "upload") {
		t.Fatalf("want upload error, got %v", err)
	}
	got := eng.CallsCopy()
	if !contains(got, "Rollback") {
		t.Errorf("expected Rollback call, got %v", got)
	}
	if contains(got, "StartProcesses") || contains(got, "HealthCheck") {
		t.Errorf("leaked post-failure stages: %v", got)
	}
}

func TestDeploy_HealthCheckFailureTriggersRollback(t *testing.T) {
	eng := &enginetest.Engine{FailHealthCheck: errors.New("502")}
	r := &Runner{Engine: eng}

	err := r.Deploy(context.Background(), baseRelease())
	if err == nil || !strings.Contains(err.Error(), "health") {
		t.Fatalf("want health-check error, got %v", err)
	}
	if !contains(eng.CallsCopy(), "Rollback") {
		t.Errorf("expected Rollback call, got %v", eng.CallsCopy())
	}
}

func TestDeploy_NoRollbackOptionSkipsRollback(t *testing.T) {
	eng := &enginetest.Engine{FailUploadArtifacts: errors.New("sftp down")}
	r := &Runner{Engine: eng, Options: Options{NoRollback: true}}

	err := r.Deploy(context.Background(), baseRelease())
	if err == nil {
		t.Fatalf("want error, got nil")
	}
	if contains(eng.CallsCopy(), "Rollback") {
		t.Errorf("Rollback called despite NoRollback: %v", eng.CallsCopy())
	}
}

func TestDeploy_RollbackUnsupportedSurfacedCleanly(t *testing.T) {
	eng := &enginetest.Engine{
		FailUploadArtifacts: errors.New("sftp down"),
		FailRollback:        engine.ErrRollbackUnsupported,
	}
	r := &Runner{Engine: eng}

	err := r.Deploy(context.Background(), baseRelease())
	if err == nil || !strings.Contains(err.Error(), "upload") {
		t.Fatalf("want upload error, got %v", err)
	}
	if strings.Contains(err.Error(), "rollback also failed") {
		t.Errorf("unsupported-rollback should not wrap into phase error: %v", err)
	}
}

func TestDeploy_RollbackFailureWrappedIntoError(t *testing.T) {
	eng := &enginetest.Engine{
		FailUploadArtifacts: errors.New("sftp down"),
		FailRollback:        errors.New("rollback broke"),
	}
	r := &Runner{Engine: eng}

	err := r.Deploy(context.Background(), baseRelease())
	if err == nil {
		t.Fatalf("want error, got nil")
	}
	msg := err.Error()
	if !strings.Contains(msg, "upload") || !strings.Contains(msg, "rollback also failed") {
		t.Errorf("want combined error, got %v", err)
	}
}

func TestDeploy_PreHookFailureShortCircuits(t *testing.T) {
	eng := &enginetest.Engine{}
	r := &Runner{
		Engine: eng,
		ExecHook: func(_ context.Context, _ string) error {
			return errors.New("build broke")
		},
	}
	rel := baseRelease()
	rel.Hooks.PreDeploy = []string{"make build"}

	err := r.Deploy(context.Background(), rel)
	if err == nil || !strings.Contains(err.Error(), "pre_deploy") {
		t.Fatalf("want pre_deploy error, got %v", err)
	}
	if len(eng.CallsCopy()) != 0 {
		t.Errorf("engine should not have been called, got %v", eng.CallsCopy())
	}
}

func TestDeploy_PostHookFailureIsReportedButDoesNotRollback(t *testing.T) {
	eng := &enginetest.Engine{}
	calls := 0
	r := &Runner{
		Engine: eng,
		ExecHook: func(_ context.Context, _ string) error {
			calls++
			return errors.New("slack down")
		},
	}
	rel := baseRelease()
	rel.Hooks.PostDeploy = []string{"notify slack"}

	err := r.Deploy(context.Background(), rel)
	if err == nil || !strings.Contains(err.Error(), "post_deploy") {
		t.Fatalf("want post_deploy error, got %v", err)
	}
	if contains(eng.CallsCopy(), "Rollback") {
		t.Errorf("post-hook failure should not trigger Rollback: %v", eng.CallsCopy())
	}
}

func TestDeploy_EmptyHookStringsAreSkipped(t *testing.T) {
	eng := &enginetest.Engine{}
	var invoked int
	r := &Runner{
		Engine: eng,
		ExecHook: func(_ context.Context, cmd string) error {
			if cmd != "" {
				invoked++
			}
			return nil
		},
	}
	rel := baseRelease()
	rel.Hooks.PreDeploy = []string{"", "  ", "echo real"}

	if err := r.Deploy(context.Background(), rel); err != nil {
		t.Fatalf("Deploy: %v", err)
	}
	if invoked != 1 {
		t.Errorf("want 1 real hook invocation, got %d", invoked)
	}
}

func TestDeploy_NoCaddyBlocks_IsANoOpEvenOnAnEngineThatDoesNotSupportIt(t *testing.T) {
	eng := &enginetest.Engine{}
	r := &Runner{Engine: eng}
	rel := baseRelease() // rel.Caddy is nil

	if err := r.Deploy(context.Background(), rel); err != nil {
		t.Fatalf("Deploy: %v, want nil — an engine not implementing caddyTransportProvider must not matter when no caddy: blocks are declared", err)
	}
}

func TestDeploy_CaddyDeclaredButEngineDoesNotSupportIt_ReturnsClearError(t *testing.T) {
	eng := &enginetest.Engine{}
	r := &Runner{Engine: eng}
	rel := baseRelease()
	rel.Caddy = []caddy.Spec{caddySpec()}

	err := r.Deploy(context.Background(), rel)
	if err == nil || !strings.Contains(err.Error(), "does not support managing Caddy") {
		t.Fatalf("Deploy() error = %v, want a clear does-not-support error", err)
	}
	if contains(eng.CallsCopy(), "Rollback") {
		t.Errorf("unsupported-caddy should not trigger Rollback: %v", eng.CallsCopy())
	}
}

func TestDeploy_CaddySupported_EnsuresTheBlockAndContinuesToPostDeployHooks(t *testing.T) {
	tr := &stubTransport{}
	eng := &engineWithCaddy{Engine: &enginetest.Engine{}, transport: tr}
	var hookCalls []string
	r := &Runner{
		Engine: eng,
		ExecHook: func(_ context.Context, cmd string) error {
			hookCalls = append(hookCalls, cmd)
			return nil
		},
	}
	rel := baseRelease()
	rel.Caddy = []caddy.Spec{caddySpec()}
	rel.Hooks.PostDeploy = []string{"echo done"}

	if err := r.Deploy(context.Background(), rel); err != nil {
		t.Fatalf("Deploy: %v, want nil", err)
	}
	if content, ok := tr.files["/etc/caddy/Caddyfile"]; !ok || !caddy.Detect(string(content), "coco-iam") {
		t.Fatalf("expected the managed block to have been written via the engine's transport, files=%v", tr.files)
	}
	if len(hookCalls) != 1 || hookCalls[0] != "echo done" {
		t.Errorf("post_deploy hooks should still run after a successful caddy step: %v", hookCalls)
	}
}

func TestDeploy_CaddyFailure_ReportedButDoesNotRollbackOrRunPostDeployHooks(t *testing.T) {
	tr := &stubTransport{failRun: errors.New("invalid Caddyfile syntax")}
	eng := &engineWithCaddy{Engine: &enginetest.Engine{}, transport: tr}
	var hookCalls []string
	r := &Runner{
		Engine: eng,
		ExecHook: func(_ context.Context, cmd string) error {
			hookCalls = append(hookCalls, cmd)
			return nil
		},
	}
	rel := baseRelease()
	rel.Caddy = []caddy.Spec{caddySpec()}
	rel.Hooks.PostDeploy = []string{"echo done"}

	err := r.Deploy(context.Background(), rel)
	if err == nil || !strings.Contains(err.Error(), "caddy") {
		t.Fatalf("Deploy() error = %v, want a caddy-qualified error", err)
	}
	if contains(eng.CallsCopy(), "Rollback") {
		t.Errorf("caddy failure should not trigger Rollback — the release itself is healthy: %v", eng.CallsCopy())
	}
	if len(hookCalls) != 0 {
		t.Errorf("post_deploy hooks should not run after a caddy failure: %v", hookCalls)
	}
}

func TestDeploy_CaddyTransportUnavailable_ReturnsError(t *testing.T) {
	eng := &engineWithCaddy{Engine: &enginetest.Engine{}, transportErr: errors.New("ssh: engine not connected yet")}
	r := &Runner{Engine: eng}
	rel := baseRelease()
	rel.Caddy = []caddy.Spec{caddySpec()}

	err := r.Deploy(context.Background(), rel)
	if err == nil || !strings.Contains(err.Error(), "get transport") {
		t.Fatalf("Deploy() error = %v, want a get-transport error", err)
	}
}

func equal(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func contains(ss []string, needle string) bool {
	for _, s := range ss {
		if s == needle {
			return true
		}
	}
	return false
}
