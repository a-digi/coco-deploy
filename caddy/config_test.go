package caddy

import "testing"

func validSpec() Spec {
	return Spec{
		RemotePath: "/etc/caddy/Caddyfile",
		BlockID:    "coco-iam",
		Block:      "coco-iam.example.com {\n  reverse_proxy localhost:2026\n}",
	}
}

func TestValidate_AcceptsAWellFormedSpec(t *testing.T) {
	s := validSpec()
	if err := s.Validate(); err != nil {
		t.Fatalf("Validate() error = %v, want nil", err)
	}
}

func TestValidate_DefaultsReloadCommandWhenEmpty(t *testing.T) {
	s := validSpec()
	if err := s.Validate(); err != nil {
		t.Fatalf("Validate() error = %v", err)
	}
	if s.ReloadCommand != defaultReloadCommand {
		t.Fatalf("ReloadCommand = %q, want default %q", s.ReloadCommand, defaultReloadCommand)
	}
}

func TestValidate_PreservesExplicitReloadCommand(t *testing.T) {
	s := validSpec()
	s.ReloadCommand = "caddy reload --config /etc/caddy/Caddyfile"
	if err := s.Validate(); err != nil {
		t.Fatalf("Validate() error = %v", err)
	}
	if s.ReloadCommand != "caddy reload --config /etc/caddy/Caddyfile" {
		t.Fatalf("ReloadCommand = %q, want the explicit value preserved", s.ReloadCommand)
	}
}

func TestValidate_RequiresRemotePath(t *testing.T) {
	s := validSpec()
	s.RemotePath = ""
	if err := s.Validate(); err == nil {
		t.Fatal("Validate() error = nil, want an error for missing remote_path")
	}
}

func TestValidate_RequiresBlockID(t *testing.T) {
	s := validSpec()
	s.BlockID = ""
	if err := s.Validate(); err == nil {
		t.Fatal("Validate() error = nil, want an error for missing block_id")
	}
}

func TestValidate_RejectsWhitespaceInBlockID(t *testing.T) {
	s := validSpec()
	s.BlockID = "coco iam"
	if err := s.Validate(); err == nil {
		t.Fatal("Validate() error = nil, want an error for a block_id containing whitespace")
	}
}

func TestValidate_RequiresBlock(t *testing.T) {
	s := validSpec()
	s.Block = ""
	if err := s.Validate(); err == nil {
		t.Fatal("Validate() error = nil, want an error for missing block")
	}
}
