package caddy

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"strings"
	"testing"
)

// hostTransport answers each check of the server with the next entry of
// checks and notes whether something was installed.
type hostTransport struct {
	checks     []string
	installErr error
	installOut string
	installed  int
	other      []string
}

func (h *hostTransport) ReadFile(context.Context, string) ([]byte, error) {
	return nil, os.ErrNotExist
}

func (h *hostTransport) WriteFile(_ context.Context, path string, _ []byte, _ os.FileMode) error {
	h.other = append(h.other, "write "+path)
	return nil
}

func (h *hostTransport) Run(_ context.Context, cmd string) (string, error) {
	switch {
	case cmd == shellCommand(inspectScript):
		out := h.checks[0]
		if len(h.checks) > 1 {
			h.checks = h.checks[1:]
		}
		return out, nil
	case cmd == shellCommand(installScript("2.11.9")):
		h.installed++
		return h.installOut, h.installErr
	default:
		h.other = append(h.other, cmd)
		return "", nil
	}
}

const freshUbuntu = "system=ubuntu\nuser=0\nsystemd=yes\nservice=inactive\nportcheck=ok"

func withCaddy(version, service string) string {
	return "system=ubuntu\nuser=0\nsystemd=yes\ncaddy=" + version + "\nservice=" + service +
		"\nportcheck=ok\nport=*:80 users:((\"caddy\",pid=7,fd=3))"
}

func TestEnsureServer(t *testing.T) {
	running := withCaddy("v2.11.9 h1:abc=", "active")
	tests := map[string]struct {
		checks        []string
		installErr    error
		installOut    string
		wantInstalled int
		wantReport    string
		wantErr       string
	}{
		"missing: installs it":                   {checks: []string{freshUbuntu, running}, wantInstalled: 1, wantReport: "installing 2.11.9"},
		"missing on Debian: installs it":         {checks: []string{strings.Replace(freshUbuntu, "ubuntu", "debian", 1), running}, wantInstalled: 1},
		"same version: changes nothing":          {checks: []string{running}, wantReport: "is running"},
		"newer version: keeps it":                {checks: []string{withCaddy("v2.12.0", "active")}, wantReport: "keeps it"},
		"older version: stops":                   {checks: []string{withCaddy("v2.10.2", "active")}, wantErr: "caddy-upgrade"},
		"older, 2.9 is less than 2.11: stops":    {checks: []string{withCaddy("2.9.1", "active")}, wantErr: "caddy-upgrade"},
		"pre-release of the same version: stops": {checks: []string{withCaddy("v2.11.9-beta.1", "active")}, wantErr: "caddy-upgrade"},
		"unreadable version: stops":              {checks: []string{withCaddy("(devel)", "active")}, wantErr: "cannot be read"},
		"no version at all: stops":               {checks: []string{withCaddy("", "active")}, wantErr: "cannot be read"},
		"service stopped: stops":                 {checks: []string{withCaddy("v2.11.9", "inactive")}, wantErr: "not running"},
		"other system: stops":                    {checks: []string{strings.Replace(freshUbuntu, "ubuntu", "alpine", 1)}, wantErr: `"alpine"`},
		"no systemd: stops":                      {checks: []string{strings.Replace(freshUbuntu, "systemd=yes\n", "", 1)}, wantErr: "systemd"},
		"not root: stops":                        {checks: []string{strings.Replace(freshUbuntu, "user=0", "user=1000", 1)}, wantErr: "needs root"},
		"ports cannot be checked: stops":         {checks: []string{strings.Replace(freshUbuntu, "\nportcheck=ok", "", 1)}, wantErr: "could not be checked"},
		"port in use: stops and names it":        {checks: []string{freshUbuntu + "\nport=0.0.0.0:80 users:((\"nginx\",pid=5,fd=6))"}, wantErr: "nginx"},
		"installation fails: shows the reason":   {checks: []string{freshUbuntu}, installErr: errors.New("exit 100"), installOut: "E: Version '2.11.9' was not found", wantInstalled: 1, wantErr: "was not found"},
		"installed but not running: stops":       {checks: []string{freshUbuntu, withCaddy("v2.11.9", "failed")}, wantInstalled: 1, wantErr: "failed"},
		"installed but nothing there: stops":     {checks: []string{freshUbuntu, freshUbuntu}, wantInstalled: 1, wantErr: "no caddy command"},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			tr := &hostTransport{checks: tc.checks, installErr: tc.installErr, installOut: tc.installOut}
			var reports []string
			err := EnsureServer(context.Background(), tr, ServerSpec{Version: "2.11.9"}, func(m string) { reports = append(reports, m) })

			if tc.wantErr == "" && err != nil {
				t.Fatalf("error = %v, want none", err)
			}
			if tc.wantErr != "" && (err == nil || !strings.Contains(err.Error(), tc.wantErr)) {
				t.Fatalf("error = %v, want it to contain %q", err, tc.wantErr)
			}
			if tr.installed != tc.wantInstalled {
				t.Errorf("installed %d times, want %d", tr.installed, tc.wantInstalled)
			}
			if len(tr.other) != 0 {
				t.Errorf("unexpected changes on the server: %v", tr.other)
			}
			if got := strings.Join(reports, "\n"); !strings.Contains(got, tc.wantReport) {
				t.Errorf("reports = %q, want %q", got, tc.wantReport)
			}
		})
	}
}

// The version becomes part of a command that runs as root.
func TestServerSpec_AcceptsOnlyACompleteVersion(t *testing.T) {
	if err := (ServerSpec{Version: "2.11.9"}).Validate(); err != nil {
		t.Errorf("2.11.9: %v", err)
	}
	for _, version := range []string{"", "2", "2.11", "v2.11.9", "latest", "2.11.9; reboot", "2.11.9\nreboot", "$(reboot)"} {
		if err := (ServerSpec{Version: version}).Validate(); err == nil {
			t.Errorf("%q was accepted", version)
		}
	}
}

func TestScripts_AreValidShell(t *testing.T) {
	for name, script := range map[string]string{"check": inspectScript, "installation": installScript("2.11.9")} {
		if out, err := exec.Command("sh", "-n", "-c", script).CombinedOutput(); err != nil {
			t.Errorf("%s: %v: %s", name, err, out)
		}
		if strings.Contains(script, "@VERSION@") || strings.Contains(script, "@FINGERPRINT@") {
			t.Errorf("%s: a placeholder was not replaced", name)
		}
	}
}
