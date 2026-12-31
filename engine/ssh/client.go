package ssh

import (
	"archive/tar"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/user"
	"path/filepath"
	"strings"
	"sync"

	"github.com/pkg/sftp"
	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/agent"
	"golang.org/x/crypto/ssh/knownhosts"
)

type Client struct {
	cfg  *Config
	sshc *ssh.Client
	sftp *sftp.Client
}

// Dial opens a new SSH+SFTP connection to cfg's host, authenticating
// per cfg's key_file/password/agent precedence and verifying the host
// key per cfg's known_hosts_file setting. Exported so other coco-deploy
// packages (e.g. a Caddy config manager) can reuse the same
// battle-tested connection/auth logic against the same ssh: config
// block a deploy.yaml already declares, without re-implementing it.
func Dial(ctx context.Context, cfg *Config) (*Client, error) {
	authMethods, err := buildAuthMethods(cfg)
	if err != nil {
		return nil, err
	}
	hostKey, err := buildHostKeyCallback(cfg)
	if err != nil {
		return nil, err
	}
	sshCfg := &ssh.ClientConfig{
		User:            cfg.User,
		Auth:            authMethods,
		HostKeyCallback: hostKey,
		Timeout:         cfg.connectTimeout(),
	}

	addr := fmt.Sprintf("%s:%d", cfg.Host, cfg.Port)
	d := net.Dialer{Timeout: cfg.connectTimeout()}
	conn, err := d.DialContext(ctx, "tcp", addr)
	if err != nil {
		return nil, fmt.Errorf("ssh: tcp dial %s: %w", addr, err)
	}
	sshConn, chans, reqs, err := ssh.NewClientConn(conn, addr, sshCfg)
	if err != nil {
		_ = conn.Close()
		return nil, fmt.Errorf("ssh: handshake %s: %w", addr, err)
	}
	sshc := ssh.NewClient(sshConn, chans, reqs)

	sftpc, err := sftp.NewClient(sshc)
	if err != nil {
		_ = sshc.Close()
		return nil, fmt.Errorf("ssh: sftp subsystem: %w", err)
	}
	return &Client{cfg: cfg, sshc: sshc, sftp: sftpc}, nil
}

func (c *Client) Close() error {
	var firstErr error
	if c.sftp != nil {
		if err := c.sftp.Close(); err != nil {
			firstErr = err
		}
	}
	if c.sshc != nil {
		if err := c.sshc.Close(); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}

func (c *Client) Run(ctx context.Context, cmd string) (string, error) {
	full := c.withSudo(cmd)
	s, err := c.sshc.NewSession()
	if err != nil {
		return "", err
	}
	defer s.Close()

	done := make(chan struct{})
	var buf combinedOutput
	s.Stdout = &buf
	s.Stderr = &buf

	if err := s.Start(full); err != nil {
		return "", fmt.Errorf("ssh: start %q: %w", full, err)
	}

	go func() {
		select {
		case <-ctx.Done():
			_ = s.Signal(ssh.SIGTERM)
			_ = s.Close()
		case <-done:
		}
	}()

	err = s.Wait()
	close(done)
	out := strings.TrimRight(buf.String(), "\n")
	if err != nil {
		return out, fmt.Errorf("ssh: %q: %w (output: %s)", full, err, out)
	}
	return out, nil
}

// combinedOutput collects stdout and stderr of one command. The ssh
// package writes both at the same time, and a plain bytes.Buffer then
// loses text.
type combinedOutput struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (o *combinedOutput) Write(p []byte) (int, error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.buf.Write(p)
}

func (o *combinedOutput) String() string {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.buf.String()
}

func (c *Client) MkdirAll(ctx context.Context, p string) error {
	_, err := c.Run(ctx, fmt.Sprintf("mkdir -p %s", shellQuote(p)))
	return err
}

func (c *Client) UploadFile(ctx context.Context, localPath, remotePath string, mode os.FileMode) error {
	if err := c.MkdirAll(ctx, filepath.ToSlash(filepath.Dir(remotePath))); err != nil {
		return err
	}
	src, err := os.Open(localPath)
	if err != nil {
		return fmt.Errorf("open %s: %w", localPath, err)
	}
	defer src.Close()

	dst, err := c.sftp.OpenFile(remotePath, os.O_WRONLY|os.O_CREATE|os.O_TRUNC)
	if err != nil {
		return fmt.Errorf("sftp create %s: %w", remotePath, err)
	}
	if _, err := io.Copy(dst, src); err != nil {
		_ = dst.Close()
		return fmt.Errorf("sftp copy %s: %w", remotePath, err)
	}
	if err := dst.Close(); err != nil {
		return fmt.Errorf("sftp close %s: %w", remotePath, err)
	}
	if mode != 0 {
		if err := c.sftp.Chmod(remotePath, mode); err != nil {
			return fmt.Errorf("sftp chmod %s: %w", remotePath, err)
		}
	}
	return nil
}

func (c *Client) UploadDir(ctx context.Context, localDir, remoteDir string) error {
	if err := c.MkdirAll(ctx, remoteDir); err != nil {
		return err
	}
	s, err := c.sshc.NewSession()
	if err != nil {
		return err
	}
	defer s.Close()

	stdin, err := s.StdinPipe()
	if err != nil {
		return err
	}

	var errBuf bytes.Buffer
	s.Stderr = &errBuf

	cmd := c.withSudo(fmt.Sprintf("tar -xpf - -C %s", shellQuote(remoteDir)))
	if err := s.Start(cmd); err != nil {
		return fmt.Errorf("ssh: start tar: %w", err)
	}

	tarErr := streamTar(localDir, stdin)
	_ = stdin.Close()
	waitErr := s.Wait()
	if tarErr != nil {
		return fmt.Errorf("ssh: tar stream: %w", tarErr)
	}
	if waitErr != nil {
		return fmt.Errorf("ssh: remote tar: %w (stderr: %s)", waitErr, strings.TrimSpace(errBuf.String()))
	}
	return nil
}

func (c *Client) Symlink(ctx context.Context, target, linkPath string) error {
	cmd := fmt.Sprintf("ln -sfn %s %s", shellQuote(target), shellQuote(linkPath))
	_, err := c.Run(ctx, cmd)
	return err
}

// ReadFile returns remotePath's full contents. Returns an error
// wrapping os.ErrNotExist-compatible behavior from the sftp package
// when remotePath doesn't exist — callers that treat "missing file"
// as a valid state (e.g. a Caddy config manager creating one for the
// first time) should check with errors.Is(err, os.ErrNotExist) via
// sftp's own error wrapping rather than assuming presence.
func (c *Client) ReadFile(ctx context.Context, remotePath string) ([]byte, error) {
	f, err := c.sftp.Open(remotePath)
	if err != nil {
		return nil, fmt.Errorf("sftp open %s: %w", remotePath, err)
	}
	defer f.Close()
	data, err := io.ReadAll(f)
	if err != nil {
		return nil, fmt.Errorf("sftp read %s: %w", remotePath, err)
	}
	return data, nil
}

func (c *Client) WriteFile(ctx context.Context, remotePath string, data []byte, mode os.FileMode) error {
	if err := c.MkdirAll(ctx, filepath.ToSlash(filepath.Dir(remotePath))); err != nil {
		return err
	}
	f, err := c.sftp.OpenFile(remotePath, os.O_WRONLY|os.O_CREATE|os.O_TRUNC)
	if err != nil {
		return err
	}
	if _, err := f.Write(data); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	if mode != 0 {
		return c.sftp.Chmod(remotePath, mode)
	}
	return nil
}

func (c *Client) Stat(remotePath string) (os.FileInfo, error) {
	return c.sftp.Stat(remotePath)
}

func (c *Client) ReadlinkSafe(remotePath string) string {
	target, err := c.sftp.ReadLink(remotePath)
	if err != nil {
		return ""
	}
	return target
}

func (c *Client) ListDir(remotePath string) ([]string, error) {
	fis, err := c.sftp.ReadDir(remotePath)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	out := make([]string, 0, len(fis))
	for _, fi := range fis {
		out = append(out, fi.Name())
	}
	return out, nil
}

func (c *Client) withSudo(cmd string) string {
	if !c.cfg.Sudo {
		return cmd
	}
	return "sudo " + cmd
}

func buildAuthMethods(cfg *Config) ([]ssh.AuthMethod, error) {
	if strings.TrimSpace(cfg.KeyFile) != "" {
		keyPath, err := expandHome(cfg.KeyFile)
		if err != nil {
			return nil, err
		}
		data, err := os.ReadFile(keyPath)
		if err != nil {
			return nil, fmt.Errorf("ssh: read key %s: %w", keyPath, err)
		}
		signer, err := ssh.ParsePrivateKey(data)
		if err != nil {
			return nil, fmt.Errorf("ssh: parse key %s: %w", keyPath, err)
		}
		return []ssh.AuthMethod{ssh.PublicKeys(signer)}, nil
	}
	if cfg.Password != "" {
		return []ssh.AuthMethod{ssh.Password(cfg.Password)}, nil
	}
	sock := os.Getenv("SSH_AUTH_SOCK")
	if sock == "" {
		return nil, errors.New("ssh: no key_file, password, or SSH_AUTH_SOCK — configure one of the three")
	}
	conn, err := net.Dial("unix", sock)
	if err != nil {
		return nil, fmt.Errorf("ssh: connect agent %s: %w", sock, err)
	}
	ag := agent.NewClient(conn)
	return []ssh.AuthMethod{ssh.PublicKeysCallback(ag.Signers)}, nil
}

func buildHostKeyCallback(cfg *Config) (ssh.HostKeyCallback, error) {
	if strings.EqualFold(cfg.KnownHostsFile, "insecure") {
		return ssh.InsecureIgnoreHostKey(), nil
	}
	path := strings.TrimSpace(cfg.KnownHostsFile)
	if path == "" {
		home, err := homeDir()
		if err != nil {
			return nil, err
		}
		path = filepath.Join(home, ".ssh", "known_hosts")
	} else {
		expanded, err := expandHome(path)
		if err != nil {
			return nil, err
		}
		path = expanded
	}
	cb, err := knownhosts.New(path)
	if err != nil {
		return nil, fmt.Errorf("ssh: load known_hosts %s: %w", path, err)
	}
	return cb, nil
}

func homeDir() (string, error) {
	if u, err := user.Current(); err == nil && u.HomeDir != "" {
		return u.HomeDir, nil
	}
	h := os.Getenv("HOME")
	if h == "" {
		return "", errors.New("ssh: cannot determine home directory")
	}
	return h, nil
}

func expandHome(p string) (string, error) {
	if !strings.HasPrefix(p, "~/") && p != "~" {
		return p, nil
	}
	home, err := homeDir()
	if err != nil {
		return "", err
	}
	if p == "~" {
		return home, nil
	}
	return filepath.Join(home, p[2:]), nil
}

func shellQuote(s string) string {
	var sb strings.Builder
	sb.WriteByte('\'')
	for _, r := range s {
		if r == '\'' {
			sb.WriteString(`'\''`)
			continue
		}
		sb.WriteRune(r)
	}
	sb.WriteByte('\'')
	return sb.String()
}

func streamTar(localDir string, w io.Writer) error {
	tw := tar.NewWriter(w)
	defer tw.Close()
	root := filepath.Clean(localDir)
	return filepath.Walk(root, func(p string, fi os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(root, p)
		if err != nil {
			return err
		}
		if rel == "." {
			return nil
		}
		name := filepath.ToSlash(rel)

		link := ""
		if fi.Mode()&os.ModeSymlink != 0 {
			l, err := os.Readlink(p)
			if err != nil {
				return err
			}
			link = l
		}
		hdr, err := tar.FileInfoHeader(fi, link)
		if err != nil {
			return err
		}
		hdr.Name = name
		if err := tw.WriteHeader(hdr); err != nil {
			return err
		}
		if !fi.Mode().IsRegular() {
			return nil
		}
		f, err := os.Open(p)
		if err != nil {
			return err
		}
		defer f.Close()
		_, err = io.Copy(tw, f)
		return err
	})
}
