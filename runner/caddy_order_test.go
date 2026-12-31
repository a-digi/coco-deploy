package runner

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/a-digi/coco-deploy/caddy"
	"github.com/a-digi/coco-deploy/engine"
	"github.com/a-digi/coco-deploy/enginetest"
)

// checkingEngine answers the health check only if the Caddy entry is
// already there, like the public address of a new site.
type checkingEngine struct {
	engineWithCaddy
	entryDuringCheck bool
}

func (e *checkingEngine) HealthCheck(ctx context.Context, rel engine.Release) error {
	data, err := e.transport.ReadFile(ctx, "/etc/caddy/Caddyfile")
	e.entryDuringCheck = err == nil && caddy.Detect(string(data), "coco-iam")
	return e.Engine.HealthCheck(ctx, rel)
}

func releaseWithCaddyAndHealthCheck() engine.Release {
	rel := baseRelease()
	rel.HealthCheck.URL = "https://new.example.com"
	rel.Caddy = []caddy.Spec{caddySpec()}
	return rel
}

func TestDeploy_CaddyEntryIsThereBeforeTheHealthCheck(t *testing.T) {
	eng := &checkingEngine{engineWithCaddy: engineWithCaddy{Engine: &enginetest.Engine{}, transport: &stubTransport{}}}

	if err := (&Runner{Engine: eng}).Deploy(context.Background(), releaseWithCaddyAndHealthCheck()); err != nil {
		t.Fatalf("Deploy: %v", err)
	}
	if !eng.entryDuringCheck {
		t.Error("the health check ran before the Caddy entry was written")
	}
}

func TestDeploy_HealthCheckFails_PreviousCaddyEntriesComeBack(t *testing.T) {
	const original = "other.example.com { }\n"
	for name, noRollback := range map[string]bool{"normal": false, "with --no-rollback": true} {
		t.Run(name, func(t *testing.T) {
			tr := &stubTransport{files: map[string][]byte{"/etc/caddy/Caddyfile": []byte(original)}}
			eng := &engineWithCaddy{Engine: &enginetest.Engine{FailHealthCheck: errors.New("status 502")}, transport: tr}
			r := &Runner{Engine: eng, Options: Options{NoRollback: noRollback}}

			err := r.Deploy(context.Background(), releaseWithCaddyAndHealthCheck())
			if err == nil || !strings.Contains(err.Error(), "status 502") {
				t.Fatalf("error = %v, want the failed health check", err)
			}
			restored := string(tr.files["/etc/caddy/Caddyfile"]) == original
			rolledBack := contains(eng.CallsCopy(), "Rollback")
			if restored == noRollback || rolledBack == noRollback {
				t.Errorf("restored = %v, rolled back = %v, want both %v", restored, rolledBack, !noRollback)
			}
		})
	}
}

func TestDeploy_CaddyFails_TheHealthCheckDecidesAboutTheRelease(t *testing.T) {
	for name, health := range map[string]error{"healthy": nil, "unhealthy": errors.New("status 502")} {
		t.Run(name, func(t *testing.T) {
			tr := &stubTransport{failRun: errors.New("invalid Caddyfile syntax")}
			eng := &engineWithCaddy{Engine: &enginetest.Engine{FailHealthCheck: health}, transport: tr}

			err := (&Runner{Engine: eng}).Deploy(context.Background(), releaseWithCaddyAndHealthCheck())
			if err == nil || !strings.Contains(err.Error(), "invalid Caddyfile syntax") {
				t.Fatalf("error = %v, want the Caddy error", err)
			}
			if got, want := contains(eng.CallsCopy(), "Rollback"), health != nil; got != want {
				t.Errorf("rolled back = %v, want %v", got, want)
			}
		})
	}
}
