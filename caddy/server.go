package caddy

import (
	"context"
	"fmt"
	"regexp"
	"strconv"
	"strings"
)

// ServerSpec is the deploy YAML's optional `caddy_server:` section. It
// names the Caddy version a server needs:
//
//	caddy_server:
//	  version: "2.11.9"
//
// A missing Caddy is installed in exactly this version. An installed
// one is never changed: other sites on the same server depend on it.
type ServerSpec struct {
	Version string `yaml:"version"`
}

var exactVersion = regexp.MustCompile(`^\d+\.\d+\.\d+$`)

// Validate requires a complete version number, because the same
// deploy.yaml must always lead to the same Caddy.
func (s ServerSpec) Validate() error {
	if !exactVersion.MatchString(s.Version) {
		return fmt.Errorf("version %q must be a complete number such as \"2.11.9\", without a leading v", s.Version)
	}
	return nil
}

// EnsureServer checks the Caddy on the host before anything else is
// changed there, and installs it if it is missing. report receives
// short messages for the operator.
func EnsureServer(ctx context.Context, t Transport, spec ServerSpec, report func(string)) error {
	if err := spec.Validate(); err != nil {
		return err
	}
	host, err := inspectHost(ctx, t)
	if err != nil {
		return err
	}
	if host.installed() {
		return host.checkInstalled(spec.Version, report)
	}
	if err := host.checkInstallable(); err != nil {
		return err
	}

	report(fmt.Sprintf("Caddy is missing, installing %s", spec.Version))
	if out, err := t.Run(ctx, shellCommand(installScript(spec.Version))); err != nil {
		return fmt.Errorf("installing Caddy %s failed: %s", spec.Version, lastLines(out, err))
	}
	host, err = inspectHost(ctx, t)
	if err != nil {
		return err
	}
	if !host.installed() {
		return fmt.Errorf("Caddy %s was installed, but the server has no caddy command", spec.Version)
	}
	return host.checkInstalled(spec.Version, report)
}

// host is what inspectScript found out.
type host struct {
	system       string
	user         string
	systemd      string
	caddyVersion string
	service      string
	portUsers    []string
	portCheck    string
}

func (h host) installed() bool { return h.caddyVersion != "" }

func (h host) checkInstalled(wanted string, report func(string)) error {
	order, err := compareVersions(h.caddyVersion, wanted)
	if err != nil {
		return err
	}
	if h.service != "active" {
		return fmt.Errorf("Caddy %s is installed, but its service \"caddy\" is not running (state: %s). Look at it on the server with: systemctl status caddy", h.caddyVersion, h.service)
	}
	switch {
	case order < 0:
		return fmt.Errorf("the server has Caddy %s, older than the required %s. A deploy never updates it, because all sites on the server depend on it. Update it with: coco-deploy caddy-upgrade", h.caddyVersion, wanted)
	case order > 0:
		report(fmt.Sprintf("the server has Caddy %s, newer than %s, and keeps it", h.caddyVersion, wanted))
	default:
		report(fmt.Sprintf("Caddy %s is running", h.caddyVersion))
	}
	return nil
}

func (h host) checkInstallable() error {
	const intro = "Caddy is missing and cannot be installed: "
	switch {
	case h.system != "debian" && h.system != "ubuntu":
		return fmt.Errorf(intro+"only Debian and Ubuntu are supported, the server has %q", h.system)
	case h.systemd != "yes":
		return fmt.Errorf(intro + "the server does not use systemd")
	case h.user != "0":
		return fmt.Errorf(intro + "it needs root, or `sudo: true` in the ssh section")
	case h.portCheck != "ok":
		return fmt.Errorf(intro + "the ports 80 and 443 could not be checked, the command ss is missing")
	case len(h.portUsers) > 0:
		return fmt.Errorf(intro+"port 80 or 443 is already used by: %s", strings.Join(h.portUsers, "; "))
	}
	return nil
}

// inspectScript only reads. Every line it prints is "name=value".
const inspectScript = `
echo "system=$(. /etc/os-release 2>/dev/null; echo "$ID")"
echo "user=$(id -u)"
[ -d /run/systemd/system ] && echo systemd=yes
if command -v caddy >/dev/null 2>&1; then echo "caddy=$(caddy version 2>&1 | head -n 1)"; fi
echo "service=$(systemctl is-active caddy 2>/dev/null)"
if used=$(ss -Hltnp "( sport = :80 or sport = :443 )" 2>/dev/null); then
	echo portcheck=ok
	[ -z "$used" ] || echo "$used" | awk '{ print "port=" $4 " " $6 }'
fi
exit 0
`

func inspectHost(ctx context.Context, t Transport) (host, error) {
	out, err := t.Run(ctx, shellCommand(inspectScript))
	if err != nil {
		return host{}, fmt.Errorf("checking the server failed: %s", lastLines(out, err))
	}
	var h host
	for _, line := range strings.Split(out, "\n") {
		name, value, _ := strings.Cut(strings.TrimSpace(line), "=")
		switch name {
		case "system":
			h.system = strings.Trim(value, `"`)
		case "user":
			h.user = value
		case "systemd":
			h.systemd = value
		case "caddy":
			h.caddyVersion = "unknown"
			if fields := strings.Fields(value); len(fields) > 0 {
				h.caddyVersion = strings.TrimPrefix(fields[0], "v")
			}
		case "service":
			h.service = value
		case "portcheck":
			h.portCheck = value
		case "port":
			h.portUsers = append(h.portUsers, strings.TrimSpace(value))
		}
	}
	return h, nil
}

// signingKeyFingerprint belongs to "Caddy Web Server
// <contact@caddyserver.com>". A package source with another key is
// refused. If Caddy ever changes its key, this needs a new release.
const signingKeyFingerprint = "65760C51EDEA2017CEA2CA15155B6D79CA56EA34"

// addSourceScript adds Caddy's package source, following
// https://caddyserver.com/docs/install, plus the check of the key.
// NEEDRESTART_SUSPEND keeps Ubuntu from restarting other services. The
// script after it sets finished=yes at its end; otherwise everything
// that was added is removed again.
var addSourceScript = strings.ReplaceAll(`
set -eu
umask 022
export DEBIAN_FRONTEND=noninteractive NEEDRESTART_SUSPEND=1
apt="apt-get -q -o DPkg::Lock::Timeout=120"
source_file=/etc/apt/sources.list.d/caddy-stable.list
key_file=/usr/share/keyrings/caddy-stable-archive-keyring.gpg
work=$(mktemp -d)
finished=no
source_is_new=no
also_remove=""
clean_up() {
	rm -rf "$work"
	[ "$finished" = no ] || return 0
	if [ "$source_is_new" = yes ]; then rm -f "$source_file" "$key_file"; fi
	if [ -n "$also_remove" ]; then rm -rf "$also_remove"; fi
}
trap clean_up EXIT

missing=""
command -v curl >/dev/null 2>&1 || missing="$missing curl"
command -v gpg >/dev/null 2>&1 || missing="$missing gnupg"
[ -s /etc/ssl/certs/ca-certificates.crt ] || missing="$missing ca-certificates"
if [ -n "$missing" ]; then
	$apt update
	$apt install -y --no-install-recommends $missing
fi

curl -fsSL --proto '=https' --retry 3 -o "$work/key" https://dl.cloudsmith.io/public/caddy/stable/gpg.key
export GNUPGHOME="$work"
found=$(gpg --batch --show-keys --with-colons "$work/key" | awk -F: '$1 == "pub" { main = 1 } $1 == "fpr" && main { print $10; main = 0 }')
if [ "$found" != "@FINGERPRINT@" ]; then
	echo "The signing key of the package source is not the one of Caddy: $found"
	exit 1
fi
gpg --batch --dearmor -o "$work/key.gpg" "$work/key"

[ -e "$source_file" ] || source_is_new=yes
install -m 644 "$work/key.gpg" "$key_file"
echo "deb [signed-by=$key_file] https://dl.cloudsmith.io/public/caddy/stable/deb/debian any-version main" > "$source_file"
chmod 644 "$source_file"
$apt update
`, "@FINGERPRINT@", signingKeyFingerprint)

// installScript installs exactly this version and locks it against "apt
// upgrade". An existing Caddyfile stays as it is.
func installScript(version string) string {
	return addSourceScript + strings.ReplaceAll(`
$apt install -y --no-install-recommends -o Dpkg::Options::=--force-confold "caddy=@VERSION@"
apt-mark hold caddy
finished=yes
`, "@VERSION@", version)
}

// shellCommand makes one command out of a script, so that a leading
// sudo covers all of it.
func shellCommand(script string) string {
	return "sh -c " + shellQuote(script)
}

// lastLines is what an operator needs of a failed script. The error
// itself repeats the whole script and is used only without any output.
func lastLines(out string, err error) string {
	out = strings.TrimSpace(out)
	if out == "" && err == nil {
		return "no answer"
	}
	if out == "" {
		return err.Error()
	}
	lines := strings.Split(out, "\n")
	return strings.Join(lines[max(0, len(lines)-8):], "\n")
}

var installedVersion = regexp.MustCompile(`^(\d+)\.(\d+)\.(\d+)(-\S+)?$`)

// compareVersions returns -1, 0 or 1. A pre-release such as
// 2.12.0-beta.1 counts as older than 2.12.0.
func compareVersions(installed, wanted string) (int, error) {
	a := installedVersion.FindStringSubmatch(installed)
	b := installedVersion.FindStringSubmatch(wanted)
	if a == nil || b == nil {
		return 0, fmt.Errorf("the server has a Caddy whose version cannot be read (%q). Look at it on the server with: caddy version", installed)
	}
	for i := 1; i <= 3; i++ {
		x, _ := strconv.Atoi(a[i])
		y, _ := strconv.Atoi(b[i])
		if x != y {
			if x < y {
				return -1, nil
			}
			return 1, nil
		}
	}
	if a[4] != "" && b[4] == "" {
		return -1, nil
	}
	return 0, nil
}
