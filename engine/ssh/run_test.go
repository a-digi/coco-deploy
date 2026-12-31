package ssh

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"net"
	"strings"
	"testing"

	"golang.org/x/crypto/ssh"
)

// startServer answers every command with "from stdout" and "from stderr"
// at the same time and then with the given exit status.
func startServer(t *testing.T, exitStatus uint32) *Client {
	t.Helper()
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
			go answer(channel, sessionRequests, exitStatus)
		}
	}()

	sshc, err := ssh.Dial("tcp", listener.Addr().String(), &ssh.ClientConfig{HostKeyCallback: ssh.FixedHostKey(signer.PublicKey())})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = sshc.Close() })
	return &Client{cfg: &Config{}, sshc: sshc}
}

func answer(channel ssh.Channel, requests <-chan *ssh.Request, exitStatus uint32) {
	defer channel.Close()
	for request := range requests {
		_ = request.Reply(request.Type == "exec", nil)
		if request.Type != "exec" {
			continue
		}
		written := make(chan struct{})
		go func() {
			_, _ = channel.Stderr().Write([]byte("from stderr\n"))
			close(written)
		}()
		_, _ = channel.Write([]byte("from stdout\n"))
		<-written
		_, _ = channel.SendRequest("exit-status", false, ssh.Marshal(struct{ Status uint32 }{exitStatus}))
		return
	}
}

func TestRun_LosesNoOutput(t *testing.T) {
	client := startServer(t, 0)
	for i := range 300 {
		out, err := client.Run(context.Background(), "anything")
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(out, "from stdout") || !strings.Contains(out, "from stderr") {
			t.Fatalf("run %d: output = %q, want both parts", i, out)
		}
	}
}

func TestRun_FailedCommand_ReturnsTheOutputAndTheError(t *testing.T) {
	out, err := startServer(t, 3).Run(context.Background(), "anything")
	if err == nil || !strings.Contains(out, "from stderr") {
		t.Errorf("output = %q, error = %v", out, err)
	}
}
