package ssh

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/pkg/sftp"
	"golang.org/x/crypto/ssh"

	"github.com/a-digi/coco-deploy/engine"
)

// newHost is a real SSH and SFTP server on this computer. It runs every
// command in a shell, with a "systemctl" that fails for the release named
// in the file "broken".
func newHost(t *testing.T) (e *Engine, dir string) {
	t.Helper()
	dir = t.TempDir()
	systemctl := "#!/bin/sh\n[ ! -e " + dir + "/broken ] || [ \"$(basename \"$(readlink " + dir + "/app/current)\")\" != \"$(cat " + dir + "/broken)\" ]\n"
	if err := os.WriteFile(filepath.Join(dir, "systemctl"), []byte(systemctl), 0o755); err != nil {
		t.Fatal(err)
	}
	_, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	signer, err := ssh.NewSignerFromKey(key)
	if err != nil {
		t.Fatal(err)
	}
	serverCfg := &ssh.ServerConfig{NoClientAuth: true}
	serverCfg.AddHostKey(signer)
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = listener.Close() })
	go func() {
		conn, err := listener.Accept()
		if err != nil {
			return
		}
		_, channels, requests, err := ssh.NewServerConn(conn, serverCfg)
		if err != nil {
			return
		}
		go ssh.DiscardRequests(requests)
		for newChannel := range channels {
			channel, sessionRequests, err := newChannel.Accept()
			if err != nil {
				return
			}
			go serveSession(channel, sessionRequests, dir)
		}
	}()

	sshc, err := ssh.Dial("tcp", listener.Addr().String(), &ssh.ClientConfig{HostKeyCallback: ssh.FixedHostKey(signer.PublicKey())})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = sshc.Close() })
	sftpc, err := sftp.NewClient(sshc)
	if err != nil {
		t.Fatal(err)
	}
	cfg := &Config{TargetDir: filepath.Join(dir, "app"), Layout: LayoutCapistrano, KeepReleases: 2}
	e = New(cfg)
	e.client = &Client{cfg: cfg, sshc: sshc, sftp: sftpc}
	return e, dir
}

func serveSession(channel ssh.Channel, requests <-chan *ssh.Request, dir string) {
	defer channel.Close()
	for request := range requests {
		_ = request.Reply(request.Type == "exec" || request.Type == "subsystem", nil)
		switch request.Type {
		case "subsystem":
			if server, err := sftp.NewServer(channel); err == nil {
				_ = server.Serve()
			}
			return
		case "exec":
			var command struct{ Text string }
			_ = ssh.Unmarshal(request.Payload, &command)
			shell := exec.Command("/bin/sh", "-c", command.Text)
			shell.Env = append(os.Environ(), "PATH="+dir+":"+os.Getenv("PATH"))
			out, err := shell.CombinedOutput()
			_, _ = channel.Write(out)
			status := struct{ Status uint32 }{}
			if err != nil {
				status.Status = 1
			}
			_, _ = channel.SendRequest("exit-status", false, ssh.Marshal(status))
			return
		}
	}
}

func releaseOf(stamp string) engine.Release {
	return engine.Release{VersionStamp: stamp, Processes: []engine.Process{{Name: "app"}}}
}

// deploy does what one run of the program does; every run starts without
// knowledge of the earlier ones.
func deploy(t *testing.T, e *Engine, stamp string) {
	t.Helper()
	e.prevRelease = ""
	for _, step := range []func(context.Context, engine.Release) error{e.Preflight, e.UploadArtifacts, e.StartProcesses} {
		if err := step(context.Background(), releaseOf(stamp)); err != nil {
			t.Fatalf("deploy %s: %v", stamp, err)
		}
	}
}

func failingDeploy(t *testing.T, e *Engine, stamp string) {
	t.Helper()
	deploy(t, e, stamp)
	if err := e.Rollback(context.Background(), releaseOf(stamp)); err != nil {
		t.Fatalf("automatic rollback of %s: %v", stamp, err)
	}
}

func rollback(e *Engine) (string, error) {
	e.prevRelease = ""
	return e.RollbackToPrevious(context.Background(), releaseOf("rollback"))
}

func running(t *testing.T, e *Engine) string {
	t.Helper()
	report, err := e.Status(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	return report.CurrentVersion
}

func TestRollbackToPrevious_SkipsFailedReleases(t *testing.T) {
	e, _ := newHost(t)
	deploy(t, e, "r1")
	failingDeploy(t, e, "r2")
	deploy(t, e, "r3")

	report, err := e.Status(context.Background())
	if err != nil || report.CurrentVersion != "r3" || report.PreviousVersion != "r1" {
		t.Errorf("status = %+v, %v, want r3 and before it r1", report, err)
	}
	if got, err := rollback(e); err != nil || got != "r1" || running(t, e) != "r1" {
		t.Errorf("rollback = %q, %v, running %q, want r1", got, err, running(t, e))
	}
	if _, err := rollback(e); err == nil || !strings.Contains(err.Error(), "no release before r1") || running(t, e) != "r1" {
		t.Errorf("second rollback: error = %v, running %q", err, running(t, e))
	}
}

func TestRollbackToPrevious_OldReleaseDoesNotStart_TheRunningOneStays(t *testing.T) {
	e, dir := newHost(t)
	deploy(t, e, "r1")
	deploy(t, e, "r2")
	if err := os.WriteFile(filepath.Join(dir, "broken"), []byte("r1"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := rollback(e); err == nil || !strings.Contains(err.Error(), "r2 is running again") || running(t, e) != "r2" {
		t.Errorf("error = %v, running %q, want r2", err, running(t, e))
	}
}

func TestRollbackToPrevious_ReleasesWithoutANote_UsesTheNextOlderOne(t *testing.T) {
	e, dir := newHost(t)
	for _, stamp := range []string{"r1", "r2", "r3"} {
		deploy(t, e, stamp)
		if err := os.Remove(filepath.Join(dir, "app/releases", stamp, previousReleaseFile)); err != nil {
			t.Fatal(err)
		}
	}
	if got, err := rollback(e); err != nil || got != "r2" {
		t.Errorf("rollback = %q, %v, want r2", got, err)
	}
}

func TestRollbackToPrevious_NothingToGoBackTo(t *testing.T) {
	e, _ := newHost(t)
	if _, err := rollback(e); err == nil || !strings.Contains(err.Error(), "nothing is deployed") {
		t.Errorf("empty server: error = %v", err)
	}
	e.cfg.Layout = LayoutFlat
	if _, err := rollback(e); !errors.Is(err, engine.ErrRollbackUnsupported) {
		t.Errorf("layout flat: error = %v", err)
	}
}

func TestPruneOldReleases_KeepsTheReleaseToGoBackTo(t *testing.T) {
	e, _ := newHost(t) // keeps 2 releases
	deploy(t, e, "r1")
	for _, stamp := range []string{"r2", "r3", "r4"} {
		failingDeploy(t, e, stamp)
	}
	deploy(t, e, "r5")
	if err := e.PruneOldReleases(context.Background()); err != nil {
		t.Fatal(err)
	}
	if got, err := rollback(e); err != nil || got != "r1" {
		t.Errorf("rollback = %q, %v, want r1", got, err)
	}
}
