package ssh

import "testing"

func TestPaths_BasicLayout(t *testing.T) {
	p := newPaths("/opt/coco-iam/")
	if p.base != "/opt/coco-iam" {
		t.Errorf("base not normalised: %q", p.base)
	}
	if p.releases != "/opt/coco-iam/releases" {
		t.Errorf("releases: %q", p.releases)
	}
	if p.shared != "/opt/coco-iam/shared" {
		t.Errorf("shared: %q", p.shared)
	}
	if p.current != "/opt/coco-iam/current" {
		t.Errorf("current: %q", p.current)
	}
}

func TestPaths_ReleaseDir(t *testing.T) {
	p := newPaths("/opt/coco-iam")
	got := p.releaseDir("20260424T120000Z-abc")
	want := "/opt/coco-iam/releases/20260424T120000Z-abc"
	if got != want {
		t.Errorf("releaseDir: got %q want %q", got, want)
	}
}

func TestPaths_ArtifactPath_RelativeTargetJoinsRelease(t *testing.T) {
	p := newPaths("/opt/coco-iam")
	got := p.artifactPath("stampX", "bin/coco-iam")
	want := "/opt/coco-iam/releases/stampX/bin/coco-iam"
	if got != want {
		t.Errorf("got %q want %q", got, want)
	}
}

func TestPaths_ArtifactPath_AbsoluteTargetBypassesReleaseDir(t *testing.T) {
	p := newPaths("/opt/coco-iam")
	got := p.artifactPath("stampX", "/etc/systemd/system/coco-iam.service")
	want := "/etc/systemd/system/coco-iam.service"
	if got != want {
		t.Errorf("absolute target should bypass release dir: got %q want %q", got, want)
	}
}

func TestPaths_EnvFileLivesInShared(t *testing.T) {
	p := newPaths("/opt/coco-iam")
	if p.envFile() != "/opt/coco-iam/shared/.env" {
		t.Errorf("envFile: %q", p.envFile())
	}
}
