package caddy

import (
	"fmt"
	"strings"
)

const defaultReloadCommand = "systemctl reload caddy"

// Spec is one entry of the deploy YAML's `caddy:` list — a single,
// idempotently-managed block of Caddy config to ensure exists on a
// remote host.
//
//	caddy:
//	  - remote_path: /etc/caddy/Caddyfile
//	    block_id: coco-iam
//	    block: |
//	      coco-iam.example.com {
//	        reverse_proxy localhost:2026
//	      }
//	    reload_command: "systemctl reload caddy"   # optional, this is the default
type Spec struct {
	RemotePath    string `yaml:"remote_path"`
	BlockID       string `yaml:"block_id"`
	Block         string `yaml:"block"`
	ReloadCommand string `yaml:"reload_command,omitempty"`
}

// Validate checks that Spec's required fields are set and fills in
// ReloadCommand's default when empty. Call once per Spec after
// decoding, via a pointer receiver so the default actually sticks on
// the caller's own value — e.g. when ranging a []Spec by index:
// `if err := specs[i].Validate(); err != nil { ... }`.
func (s *Spec) Validate() error {
	if strings.TrimSpace(s.RemotePath) == "" {
		return fmt.Errorf("caddy: remote_path is required")
	}
	if strings.TrimSpace(s.BlockID) == "" {
		return fmt.Errorf("caddy: block_id is required")
	}
	if strings.ContainsAny(s.BlockID, " \t\n\r") {
		return fmt.Errorf("caddy: block_id %q must not contain whitespace — it's embedded directly into a single-line sentinel comment", s.BlockID)
	}
	if strings.TrimSpace(s.Block) == "" {
		return fmt.Errorf("caddy: block is required")
	}
	if strings.TrimSpace(s.ReloadCommand) == "" {
		s.ReloadCommand = defaultReloadCommand
	}
	return nil
}
