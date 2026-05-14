package ssh

import (
	"path"
)

type paths struct {
	base     string
	releases string
	shared   string
	current  string
}

func newPaths(targetDir string) paths {
	base := path.Clean(targetDir)
	return paths{
		base:     base,
		releases: path.Join(base, "releases"),
		shared:   path.Join(base, "shared"),
		current:  path.Join(base, "current"),
	}
}

func (p paths) releaseDir(stamp string) string {
	return path.Join(p.releases, stamp)
}

func (p paths) artifactPath(stamp, target string) string {
	if len(target) > 0 && target[0] == '/' {
		return path.Clean(target)
	}
	return path.Join(p.releaseDir(stamp), target)
}

func (p paths) envFile() string {
	return path.Join(p.shared, ".env")
}

func (p paths) flatArtifactPath(target string) string {
	if len(target) > 0 && target[0] == '/' {
		return path.Clean(target)
	}
	return path.Join(p.base, target)
}

func (p paths) flatEnvFile() string {
	return path.Join(p.base, ".env")
}
