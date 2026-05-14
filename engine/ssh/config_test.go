package ssh

import (
	"strings"
	"testing"
	"time"

	"gopkg.in/yaml.v3"
)

func decode(t *testing.T, src string) *yaml.Node {
	t.Helper()
	var n yaml.Node
	if err := yaml.Unmarshal([]byte(src), &n); err != nil {
		t.Fatalf("yaml: %v", err)
	}
	if n.Kind == yaml.DocumentNode && len(n.Content) > 0 {
		return n.Content[0]
	}
	return &n
}

func TestParseConfig_DefaultsApplied(t *testing.T) {
	n := decode(t, `
host: iam.example.com
user: deploy
target_dir: /opt/coco-iam
`)
	cfg, err := parseConfig(n, nil)
	if err != nil {
		t.Fatalf("parseConfig: %v", err)
	}
	if cfg.Port != 22 {
		t.Errorf("port default: %d", cfg.Port)
	}
	if cfg.KeepReleases != 5 {
		t.Errorf("keep_releases default: %d", cfg.KeepReleases)
	}
	if cfg.connectTimeout() != 15*time.Second {
		t.Errorf("connect_timeout default: %v", cfg.connectTimeout())
	}
}

func TestParseConfig_RejectsRelativeTargetDir(t *testing.T) {
	n := decode(t, `
host: iam.example.com
user: deploy
target_dir: opt/coco-iam
`)
	_, err := parseConfig(n, nil)
	if err == nil || !strings.Contains(err.Error(), "absolute") {
		t.Fatalf("want absolute-path error, got %v", err)
	}
}

func TestParseConfig_RequiresHost(t *testing.T) {
	n := decode(t, `
user: deploy
target_dir: /opt/coco-iam
`)
	_, err := parseConfig(n, nil)
	if err == nil || !strings.Contains(err.Error(), "host") {
		t.Fatalf("want host error, got %v", err)
	}
}

func TestParseConfig_RejectsBadPort(t *testing.T) {
	n := decode(t, `
host: iam.example.com
user: deploy
target_dir: /opt/coco-iam
port: 99999
`)
	_, err := parseConfig(n, nil)
	if err == nil || !strings.Contains(err.Error(), "port") {
		t.Fatalf("want port error, got %v", err)
	}
}

func TestConfig_ConnectTimeoutFallsBackOnNonsense(t *testing.T) {
	c := &Config{ConnectTimeout: "not-a-duration"}
	if c.connectTimeout() != 15*time.Second {
		t.Errorf("fallback: %v", c.connectTimeout())
	}
	c2 := &Config{ConnectTimeout: "0s"}
	if c2.connectTimeout() != 15*time.Second {
		t.Errorf("0s should clamp to 15s floor, got %v", c2.connectTimeout())
	}
}
