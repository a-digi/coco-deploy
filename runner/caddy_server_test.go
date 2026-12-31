package runner

import (
	"context"
	"strings"
	"testing"

	"github.com/a-digi/coco-deploy/caddy"
	"github.com/a-digi/coco-deploy/enginetest"
)

type connectingEngine struct {
	engineWithCaddy
	connected bool
}

func (e *connectingEngine) Connect(context.Context) error {
	e.connected = true
	return nil
}

// answeringTransport gives the same answer to every command.
type answeringTransport struct {
	stubTransport
	answer string
}

func (a *answeringTransport) Run(context.Context, string) (string, error) { return a.answer, nil }

func deployWithCaddyServer(answer string) (*connectingEngine, error) {
	eng := &connectingEngine{engineWithCaddy: engineWithCaddy{Engine: &enginetest.Engine{}, transport: &answeringTransport{answer: answer}}}
	rel := baseRelease()
	rel.CaddyServer = &caddy.ServerSpec{Version: "2.11.9"}
	return eng, (&Runner{Engine: eng}).Deploy(context.Background(), rel)
}

func TestDeploy_UnsuitableCaddy_StopsBeforeAnyChange(t *testing.T) {
	eng, err := deployWithCaddyServer("caddy=v2.10.2\nservice=active")
	if err == nil || !strings.Contains(err.Error(), "older than") {
		t.Fatalf("error = %v, want the version problem", err)
	}
	if calls := eng.CallsCopy(); len(calls) != 0 {
		t.Errorf("the engine already worked on the server: %v", calls)
	}
}

func TestDeploy_SuitableCaddy_Continues(t *testing.T) {
	eng, err := deployWithCaddyServer("caddy=v2.11.9\nservice=active")
	if err != nil {
		t.Fatalf("Deploy: %v", err)
	}
	if !eng.connected || !contains(eng.CallsCopy(), "StartProcesses") {
		t.Errorf("connected = %v, calls = %v", eng.connected, eng.CallsCopy())
	}
}

func TestDeploy_CaddyServerWithAnEngineThatCannotCheckIt_ReturnsClearError(t *testing.T) {
	eng := &enginetest.Engine{}
	rel := baseRelease()
	rel.CaddyServer = &caddy.ServerSpec{Version: "2.11.9"}
	if err := (&Runner{Engine: eng}).Deploy(context.Background(), rel); err == nil || !strings.Contains(err.Error(), "cannot check or install Caddy") {
		t.Errorf("error = %v", err)
	}
}
