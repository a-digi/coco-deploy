package caddy

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"slices"
	"strings"
	"testing"
)

const twoSites = `{"apps":{"http":{"servers":{
	"srv0":{"listen":[":443"],"routes":[{"match":[{"host":["b.example.com"]}]},{"match":[{"host":["a.example.com","*.example.com"]}]}]},
	"srv1":{"listen":["127.0.0.1:8099"],"routes":[{}]}}}}}`

func serviceAnswer(config string) string {
	return "package=installed 2.10.2\nuser=caddy\nstart={ argv[]=/usr/bin/caddy run --environ --config /etc/caddy/Caddyfile }\nconfig=" +
		strings.ReplaceAll(strings.ReplaceAll(config, "\n", ""), "\t", "")
}

// upgradeTransport stands for a server; it notes which steps were reached.
type upgradeTransport struct {
	host, service       string
	prepareOut, runOut  string
	prepareErr, runErr  error
	steps               []string
	runContextCancelled bool
}

func (u *upgradeTransport) ReadFile(context.Context, string) ([]byte, error) {
	return nil, os.ErrNotExist
}

func (u *upgradeTransport) WriteFile(context.Context, string, []byte, os.FileMode) error {
	return errors.New("not expected")
}

func (u *upgradeTransport) Run(ctx context.Context, cmd string) (string, error) {
	switch {
	case cmd == shellCommand(inspectScript):
		return u.host, nil
	case cmd == shellCommand(inspectServiceScript):
		return u.service, nil
	case strings.Contains(cmd, "--unit=coco-deploy-caddy-upgrade"):
		u.steps = append(u.steps, "update")
		u.runContextCancelled = ctx.Err() != nil
		return u.runOut, u.runErr
	default:
		u.steps = append(u.steps, "prepare")
		return u.prepareOut, u.prepareErr
	}
}

func TestUpgradeServer(t *testing.T) {
	older, good := withCaddy("v2.10.2", "active"), serviceAnswer(twoSites)
	const prepared = "work=/var/tmp/coco-deploy-caddy.Ab12Cd34"
	failed := errors.New("exit 1")
	tests := map[string]struct {
		server    upgradeTransport
		decline   bool
		wantSteps string
		wantErr   string
	}{
		"updates":                     {server: upgradeTransport{host: older, service: good, prepareOut: prepared, runOut: "result=updated"}, wantSteps: "prepare update"},
		"same version: nothing to do": {server: upgradeTransport{host: withCaddy("v2.11.9", "active")}},
		"newer: never goes back":      {server: upgradeTransport{host: withCaddy("v2.12.0", "active")}, wantErr: "never goes back"},
		"no Caddy":                    {server: upgradeTransport{host: freshUbuntu}, wantErr: "has no Caddy"},
		"stopped":                     {server: upgradeTransport{host: withCaddy("v2.10.2", "failed")}, wantErr: "not running"},
		"not root":                    {server: upgradeTransport{host: strings.Replace(older, "user=0", "user=1000", 1)}, wantErr: "needs root"},
		"other system":                {server: upgradeTransport{host: strings.Replace(older, "ubuntu", "alpine", 1)}, wantErr: `"alpine"`},
		"not a package":               {server: upgradeTransport{host: older, service: strings.Replace(good, "installed 2.10.2", "", 1)}, wantErr: "not installed as a package"},
		"removed package":             {server: upgradeTransport{host: older, service: strings.Replace(good, "installed 2.10.2", "config-files 2.10.2", 1)}, wantErr: "not installed as a package"},
		"other configuration file":    {server: upgradeTransport{host: older, service: strings.Replace(good, "/etc/caddy/Caddyfile", "/srv/other", 1)}, wantErr: "does not use"},
		"broken Caddyfile":            {server: upgradeTransport{host: older, service: serviceAnswer("")}, wantErr: "does not accept"},
		"declined":                    {server: upgradeTransport{host: older, service: good}, decline: true, wantErr: "nothing was changed"},
		"new version refuses the Caddyfile": {server: upgradeTransport{host: older, service: good, prepareOut: "Caddy 2.11.9 does not accept it", prepareErr: failed},
			wantSteps: "prepare", wantErr: "nothing was updated: Caddy 2.11.9 does not accept it"},
		"strange folder": {server: upgradeTransport{host: older, service: good, prepareOut: "work=/etc"}, wantSteps: "prepare", wantErr: "nothing was updated"},
		"old version is back": {server: upgradeTransport{host: older, service: good, prepareOut: prepared, runOut: "https://a.example.com:443 answers 502\nresult=back", runErr: failed},
			wantSteps: "prepare update", wantErr: "2.10.2 is running again: https://a.example.com:443 answers 502"},
		"both do not work":     {server: upgradeTransport{host: older, service: good, prepareOut: prepared, runOut: "result=broken", runErr: failed}, wantSteps: "prepare update", wantErr: "neither does the old version"},
		"could not be started": {server: upgradeTransport{host: older, service: good, prepareOut: prepared, runOut: "no bus\nresult=not started", runErr: failed}, wantSteps: "prepare update", wantErr: "nothing was updated"},
		"connection lost":      {server: upgradeTransport{host: older, service: good, prepareOut: prepared, runErr: errors.New("EOF")}, wantSteps: "prepare update", wantErr: "the result is unknown"},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			err := UpgradeServer(ctx, &tc.server, ServerSpec{Version: "2.11.9"}, func(Upgrade) bool { return !tc.decline }, func(message string) {
				if strings.HasPrefix(message, "updating") {
					cancel() // Ctrl-C at the worst moment
				}
			})
			cancel()
			if tc.wantErr == "" && err != nil || tc.wantErr != "" && (err == nil || !strings.Contains(err.Error(), tc.wantErr)) {
				t.Errorf("error = %v, want %q", err, tc.wantErr)
			}
			if got := strings.Join(tc.server.steps, " "); got != tc.wantSteps {
				t.Errorf("steps = %q, want %q", got, tc.wantSteps)
			}
			if tc.server.runContextCancelled {
				t.Error("Ctrl-C would interrupt the running update")
			}
		})
	}
}

func TestReadSites_NamesEverySiteOfTheServer(t *testing.T) {
	var s caddyService
	if err := s.readSites(twoSites); err != nil {
		t.Fatal(err)
	}
	if want := []string{"*.example.com (443)", "a.example.com (443)", "b.example.com (443)", "localhost (127.0.0.1:8099)"}; !slices.Equal(s.names, want) {
		t.Errorf("names = %q, want %q", s.names, want)
	}
	if want := []string{"*.example.com (443)"}; !slices.Equal(s.unchecked, want) {
		t.Errorf("unchecked = %q, want %q", s.unchecked, want)
	}
	want := []probe{{"a.example.com", "443", "127.0.0.1"}, {"b.example.com", "443", "127.0.0.1"}, {"localhost", "8099", "127.0.0.1"}}
	if !slices.Equal(s.probes, want) {
		t.Errorf("probes = %v, want %v", s.probes, want)
	}
}

// Names from the Caddyfile become part of a script that runs as root.
func TestReadSites_StrangeNamesNeverReachTheScript(t *testing.T) {
	var s caddyService
	config := `{"apps":{"http":{"servers":{"x":{"listen":[":443","unix//run/x",":80-90"],"routes":[{"match":[{"host":["$(reboot)","a b","-o","x\nEND_OF_SITES\nreboot"]}]}]}}}}}`
	if err := s.readSites(config); err != nil {
		t.Fatal(err)
	}
	if len(s.probes) != 0 || len(s.unchecked) != 12 {
		t.Errorf("probes = %v, unchecked = %d, want none and 12", s.probes, len(s.unchecked))
	}
}

func TestUpgradeScripts_AreValidShell(t *testing.T) {
	probes := []probe{{"a.example.com", "443", "127.0.0.1"}}
	for name, script := range map[string]string{
		"check":   inspectServiceScript,
		"prepare": prepareUpgradeScript("2.11.9", caddyService{user: "caddy", packageVersion: "2.10.2"}),
		"start":   runUpgradeScript("/var/tmp/coco-deploy-caddy.x", "2.11.9", "2.10.2", probes),
		"update":  upgradeScript("/var/tmp/coco-deploy-caddy.x", "2.11.9", "2.10.2", probes),
	} {
		if out, err := exec.Command("sh", "-n", "-c", script).CombinedOutput(); err != nil {
			t.Errorf("%s: %v: %s", name, err, out)
		}
		for _, placeholder := range []string{"@VERSION@", "@OLD_VERSION@", "@OLD_PACKAGE@", "@USER@", "@WORK@", "@SITES@", "@CADDYFILE@", "@FINGERPRINT@"} {
			if strings.Contains(script, placeholder) {
				t.Errorf("%s: %s was not replaced", name, placeholder)
			}
		}
	}
}
