// Package ssh is the SSH + SFTP deployment engine. It deploys
// artifacts to one host by writing each release into its own
// timestamped directory, atomically swapping a `current`
// symlink, and (re)starting systemd units.
//
// Directory layout on the target:
//
//	<target_dir>/
//	  releases/
//	    20260424T120000Z-abc123/   # one per deploy
//	    20260424T123412Z-def456/
//	  current -> releases/20260424T123412Z-def456
//	  shared/
//	    .env                        # rendered env file
//
// Rollback swaps the `current` symlink back to the previous
// release directory and bounces the processes — instantaneous
// because nothing is copied, only the symlink moves.
package ssh

import (
	"errors"
	"fmt"
	"strings"
	"time"

	"gopkg.in/yaml.v3"
)

// Config is the typed form of the YAML `ssh:` block.
type Config struct {
	Host           string `yaml:"host"`
	Port           int    `yaml:"port,omitempty"`
	User           string `yaml:"user"`
	KeyFile        string `yaml:"key_file,omitempty"`
	Password       string `yaml:"password,omitempty"`
	KnownHostsFile string `yaml:"known_hosts_file,omitempty"`
	TargetDir      string `yaml:"target_dir"`
	Sudo           bool   `yaml:"sudo,omitempty"`
	KeepReleases   int    `yaml:"keep_releases,omitempty"`
	ConnectTimeout string `yaml:"connect_timeout,omitempty"`
	// Layout picks the on-target directory model:
	//   capistrano (default) — releases/<stamp>/ with atomic `current` symlink swap
	//   flat — artifacts land at their declared target, no rollback
	Layout string `yaml:"layout,omitempty"`
}

const (
	LayoutCapistrano = "capistrano"
	LayoutFlat       = "flat"
)

func parseConfig(raw *yaml.Node, resolve func(string) (string, error)) (*Config, error) {
	if raw == nil {
		return nil, errors.New("ssh: missing ssh: block")
	}
	var c Config
	if err := raw.Decode(&c); err != nil {
		return nil, fmt.Errorf("ssh: decode config: %w", err)
	}
	if err := c.validate(); err != nil {
		return nil, err
	}
	c.applyDefaults()
	if c.Password != "" && resolve != nil {
		resolved, err := resolve(c.Password)
		if err != nil {
			return nil, fmt.Errorf("ssh.password: %w", err)
		}
		c.Password = resolved
	}
	return &c, nil
}

func (c *Config) validate() error {
	if strings.TrimSpace(c.Host) == "" {
		return errors.New("ssh.host is required")
	}
	if strings.TrimSpace(c.User) == "" {
		return errors.New("ssh.user is required")
	}
	if strings.TrimSpace(c.TargetDir) == "" {
		return errors.New("ssh.target_dir is required")
	}
	if !strings.HasPrefix(c.TargetDir, "/") {
		return fmt.Errorf("ssh.target_dir must be absolute, got %q", c.TargetDir)
	}
	if c.Port < 0 || c.Port > 65535 {
		return fmt.Errorf("ssh.port %d out of range", c.Port)
	}
	if c.KeepReleases < 0 {
		return fmt.Errorf("ssh.keep_releases %d cannot be negative", c.KeepReleases)
	}
	switch c.Layout {
	case "", LayoutCapistrano, LayoutFlat:
	default:
		return fmt.Errorf("ssh.layout %q must be one of: %s, %s", c.Layout, LayoutCapistrano, LayoutFlat)
	}
	return nil
}

func (c *Config) applyDefaults() {
	if c.Port == 0 {
		c.Port = 22
	}
	if c.KeepReleases == 0 {
		c.KeepReleases = 5
	}
	if strings.TrimSpace(c.ConnectTimeout) == "" {
		c.ConnectTimeout = "15s"
	}
	if c.Layout == "" {
		c.Layout = LayoutCapistrano
	}
}

func (c *Config) connectTimeout() time.Duration {
	d, err := time.ParseDuration(c.ConnectTimeout)
	if err != nil || d < time.Second {
		return 15 * time.Second
	}
	return d
}
