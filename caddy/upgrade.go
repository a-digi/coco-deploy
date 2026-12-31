package caddy

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// Upgrade is what an operator has to know before saying yes: it affects
// every site on the server, not only those of one deploy.yaml.
type Upgrade struct {
	From, To string
	Sites    []string
	// Unchecked are sites whose answer cannot be compared before and
	// after, such as wildcard names.
	Unchecked []string
}

// ErrUpgradeDeclined means that confirm said no. Nothing was changed.
var ErrUpgradeDeclined = errors.New("not confirmed, nothing was changed")

// UpgradeServer updates an installed Caddy to spec.Version. The new
// version has to accept the server's whole Caddyfile before it is
// installed. If a site that answered before does not answer afterwards,
// the old version comes back.
func UpgradeServer(ctx context.Context, t Transport, spec ServerSpec, confirm func(Upgrade) bool, report func(string)) error {
	if err := spec.Validate(); err != nil {
		return err
	}
	host, err := inspectHost(ctx, t)
	if err != nil {
		return err
	}
	if !host.installed() {
		return errors.New("the server has no Caddy. A deploy installs it")
	}
	order, err := compareVersions(host.caddyVersion, spec.Version)
	if err != nil {
		return err
	}
	if order == 0 {
		report(fmt.Sprintf("the server already has Caddy %s, nothing to do", spec.Version))
		return nil
	}
	if order > 0 {
		return fmt.Errorf("the server has Caddy %s, newer than %s. This command never goes back to an older version", host.caddyVersion, spec.Version)
	}
	if err := host.checkUpgradable(); err != nil {
		return err
	}
	service, err := inspectService(ctx, t)
	if err != nil {
		return err
	}

	upgrade := Upgrade{From: host.caddyVersion, To: spec.Version, Sites: service.names, Unchecked: service.unchecked}
	if !confirm(upgrade) {
		return ErrUpgradeDeclined
	}

	report(fmt.Sprintf("downloading Caddy %s and checking the Caddyfile with it", spec.Version))
	out, err := t.Run(ctx, shellCommand(prepareUpgradeScript(spec.Version, service)))
	if err != nil {
		return fmt.Errorf("nothing was updated: %s", lastLines(out, err))
	}
	work := valueOf(out, "work")
	if !workFolder.MatchString(work) {
		return errors.New("nothing was updated: the server did not name the folder of the download")
	}

	report("updating Caddy, all sites are briefly unreachable")
	// From here on the server works alone and must not be interrupted.
	out, err = t.Run(context.WithoutCancel(ctx), shellCommand(runUpgradeScript(work, spec.Version, host.caddyVersion, service.probes)))
	switch valueOf(out, "result") {
	case "updated":
		report(fmt.Sprintf("Caddy %s is running and the sites answer", spec.Version))
		return nil
	case "back":
		return fmt.Errorf("Caddy %s did not work, the old version %s is running again: %s", spec.Version, host.caddyVersion, lastLines(out, err))
	case "broken":
		return fmt.Errorf("Caddy %s did not work, and neither does the old version %s. Look at it on the server now with: systemctl status caddy\n%s", spec.Version, host.caddyVersion, lastLines(out, err))
	case "not started":
		return fmt.Errorf("nothing was updated, the update could not be started: %s", lastLines(out, err))
	default:
		return fmt.Errorf("the result is unknown, probably the connection was lost. The server finishes the update alone. Look at it in some minutes with: caddy version; systemctl status caddy (%s)", lastLines(out, err))
	}
}

func (h host) checkUpgradable() error {
	const intro = "Caddy cannot be updated: "
	switch {
	case h.system != "debian" && h.system != "ubuntu":
		return fmt.Errorf(intro+"only Debian and Ubuntu are supported, the server has %q", h.system)
	case h.systemd != "yes":
		return errors.New(intro + "the server does not use systemd")
	case h.user != "0":
		return errors.New(intro + "it needs root, or `sudo: true` in the ssh section")
	case h.service != "active":
		return fmt.Errorf(intro+"its service \"caddy\" is not running (state: %s)", h.service)
	}
	return nil
}

// caddyService is what the running service says about itself.
type caddyService struct {
	user           string
	packageVersion string
	names          []string
	unchecked      []string
	probes         []probe
}

// probe is one address that is asked on the server itself.
type probe struct{ host, port, address string }

const caddyfilePath = "/etc/caddy/Caddyfile"

// inspectServiceScript only reads. The configuration can contain
// secrets, so its content never becomes part of a message.
const inspectServiceScript = `
echo "package=$(dpkg-query -W -f='${db:Status-Status} ${Version}' caddy 2>/dev/null)"
echo "user=$(systemctl show -p User --value caddy)"
echo "start=$(systemctl show -p ExecStart --value caddy | tr '\n' ' ')"
echo "config=$(caddy adapt --config ` + caddyfilePath + ` 2>/dev/null)"
exit 0
`

var (
	packageVersion = regexp.MustCompile(`^installed ([0-9][0-9A-Za-z.+~:-]*)$`)
	systemUser     = regexp.MustCompile(`^[a-z_][a-z0-9_-]*$`)
	hostName       = regexp.MustCompile(`^[A-Za-z0-9]([A-Za-z0-9.-]*[A-Za-z0-9])?$`)
	workFolder     = regexp.MustCompile(`^/var/tmp/coco-deploy-caddy\.[A-Za-z0-9]+$`)
)

func inspectService(ctx context.Context, t Transport) (caddyService, error) {
	out, err := t.Run(ctx, shellCommand(inspectServiceScript))
	if err != nil {
		return caddyService{}, errors.New("checking the Caddy service failed")
	}
	var s caddyService
	installed := packageVersion.FindStringSubmatch(valueOf(out, "package"))
	if installed == nil {
		return s, errors.New("Caddy cannot be updated: it was not installed as a package, so update it the way it was installed")
	}
	s.packageVersion = installed[1]
	if s.user = valueOf(out, "user"); !systemUser.MatchString(s.user) {
		return s, errors.New("Caddy cannot be updated: its service has no user of its own")
	}
	if !strings.Contains(valueOf(out, "start"), caddyfilePath) {
		return s, errors.New("Caddy cannot be updated: its service does not use " + caddyfilePath)
	}
	if err := s.readSites(valueOf(out, "config")); err != nil {
		return s, err
	}
	return s, nil
}

func (s *caddyService) readSites(config string) error {
	var adapted struct {
		Apps struct {
			HTTP struct {
				Servers map[string]struct {
					Listen []string `json:"listen"`
					Routes []struct {
						Match []struct {
							Host []string `json:"host"`
						} `json:"match"`
					} `json:"routes"`
				} `json:"servers"`
			} `json:"http"`
		} `json:"apps"`
	}
	if err := json.Unmarshal([]byte(config), &adapted); err != nil {
		return errors.New("Caddy cannot be updated: the installed version does not accept " + caddyfilePath + ". Look at it on the server with: caddy validate --config " + caddyfilePath)
	}
	for _, server := range adapted.Apps.HTTP.Servers {
		var hosts []string
		for _, route := range server.Routes {
			if len(route.Match) == 0 {
				hosts = append(hosts, "localhost")
			}
			for _, match := range route.Match {
				if len(match.Host) == 0 {
					hosts = append(hosts, "localhost")
				}
				hosts = append(hosts, match.Host...)
			}
		}
		for _, listen := range server.Listen {
			address, port, err := net.SplitHostPort(listen)
			if address == "" || address == "0.0.0.0" {
				address = "127.0.0.1"
			}
			number, portErr := strconv.Atoi(port)
			reachable := err == nil && portErr == nil && number > 0 && number < 65536 && net.ParseIP(address).To4() != nil
			for _, name := range hosts {
				site := name + " (" + strings.TrimPrefix(listen, ":") + ")"
				s.names = append(s.names, site)
				if reachable && hostName.MatchString(name) {
					s.probes = append(s.probes, probe{host: name, port: port, address: address})
				} else {
					s.unchecked = append(s.unchecked, site)
				}
			}
		}
	}
	slices.Sort(s.names)
	s.names = slices.Compact(s.names)
	slices.Sort(s.unchecked)
	s.unchecked = slices.Compact(s.unchecked)
	slices.SortFunc(s.probes, func(a, b probe) int {
		return strings.Compare(a.host+" "+a.port+" "+a.address, b.host+" "+b.port+" "+b.address)
	})
	s.probes = slices.Compact(s.probes)
	return nil
}

// valueOf returns the last line "name=value" of out.
func valueOf(out, name string) string {
	value := ""
	for _, line := range strings.Split(out, "\n") {
		if v, ok := strings.CutPrefix(line, name+"="); ok {
			value = strings.TrimSpace(v)
		}
	}
	return value
}

// checkBackgroundScript makes sure that runUpgradeScript can start its
// service, which needs D-Bus.
const checkBackgroundScript = `
if ! systemd-run --quiet --wait --collect true; then
	echo "The server cannot run the update in the background. It probably lacks D-Bus: apt install dbus"
	exit 1
fi
`

// prepareUpgradeScript downloads the new and the old package, the old one
// for the way back, and lets the new program check the Caddyfile as the
// user of the service: as root it could leave log files behind that the
// service cannot write.
func prepareUpgradeScript(version string, s caddyService) string {
	return checkBackgroundScript + addSourceScript + strings.NewReplacer(
		"@VERSION@", version, "@OLD_PACKAGE@", s.packageVersion, "@USER@", s.user, "@CADDYFILE@", caddyfilePath,
	).Replace(`
folder=$(mktemp -d /var/tmp/coco-deploy-caddy.XXXXXXXX)
also_remove=$folder
chmod 755 "$folder"
mkdir "$folder/new" "$folder/old" "$folder/program"
(cd "$folder/new" && $apt download "caddy=@VERSION@")
(cd "$folder/old" && $apt download "caddy=@OLD_PACKAGE@") || {
	echo "The installed version @OLD_PACKAGE@ cannot be downloaded, so there would be no way back."
	exit 1
}
dpkg-deb -x "$folder"/new/*.deb "$folder/program"
home=$(getent passwd "@USER@" | cut -d: -f6)
if ! runuser -u "@USER@" -- env HOME="$home" "$folder/program/usr/bin/caddy" validate --config @CADDYFILE@ > "$folder/check" 2>&1; then
	tail -n 3 "$folder/check"
	echo "Caddy @VERSION@ does not accept @CADDYFILE@."
	exit 1
fi
finished=yes
echo "work=$folder"
`)
}

// runUpgradeScript starts the update as a service of its own, so that it
// is finished even if the connection breaks in the middle. Each try has
// its own name, because older systems keep the name of a failed one.
func runUpgradeScript(work, version, oldVersion string, probes []probe) string {
	return `
work=` + work + `
systemd-run --quiet --wait --collect --unit="coco-deploy-caddy-upgrade-${work##*.}" sh -c ` + shellQuote(upgradeScript(work, version, oldVersion, probes)) + `
status=$?
if [ -e "$work/log" ]; then cat "$work/log"; else echo "result=not started"; fi
rm -rf "$work"
exit $status
`
}

func upgradeScript(work, version, oldVersion string, probes []probe) string {
	var sites strings.Builder
	for _, p := range probes {
		fmt.Fprintf(&sites, "%s %s %s\n", p.host, p.port, p.address)
	}
	return strings.NewReplacer("@WORK@", work, "@VERSION@", version, "@OLD_VERSION@", oldVersion, "@SITES@", sites.String()).Replace(`
work=@WORK@
exec > "$work/log" 2>&1
export DEBIAN_FRONTEND=noninteractive NEEDRESTART_SUSPEND=1
exec 9> /run/coco-deploy-caddy-upgrade.lock
flock -n 9 || { echo "Another update is running on the server."; echo "result=not started"; exit 1; }
cat > "$work/sites" <<'END_OF_SITES'
@SITES@END_OF_SITES

# One line per address: "<address> <status>", 000 without an answer.
ask_sites() {
	while read -r host port address; do
		for scheme in http https; do
			status=$(curl -s -o /dev/null -m 5 -w '%{http_code}' --connect-to "::$address:$port" "$scheme://$host:$port/" < /dev/null)
			echo "$scheme://$host:$port $status"
		done
	done < "$work/sites"
}

# Names every address that answered before and does not answer now.
failed_sites() {
	ask_sites > "$work/after"
	awk 'NR == FNR { before[$1] = $2; next }
		before[$1] > 0 && before[$1] < 500 && ($2 == 0 || $2 >= 500) { print $1 " answers " $2 ", before " before[$1] }' "$work/before" "$work/after"
}

# change_to <package> <version>
change_to() {
	apt-get -q -o DPkg::Lock::Timeout=120 install -y --no-install-recommends --allow-downgrades \
		--allow-change-held-packages -o Dpkg::Options::=--force-confold "$1" || return 1
	systemctl reset-failed caddy 2>/dev/null # else systemd may refuse several starts in a row
	systemctl restart caddy || return 1
	case "$(caddy version)" in "v$2" | "v$2 "* | "$2" | "$2 "*) ;; *) echo "The installed version is not $2."; return 1 ;; esac
	end=$(($(date +%s) + 45))
	while :; do
		failed=$(failed_sites)
		if [ -z "$failed" ] && [ "$(systemctl is-active caddy)" = active ]; then return 0; fi
		[ "$(date +%s)" -lt "$end" ] || break
		sleep 2
	done
	echo "$failed"
	return 1
}

ask_sites > "$work/before"
if change_to "$(echo "$work"/new/*.deb)" "@VERSION@"; then
	result=updated
else
	journalctl --no-pager -q -o cat -n 3 -u caddy
	reason=$(tail -n 6 "$work/log")
	if change_to "$(echo "$work"/old/*.deb)" "@OLD_VERSION@"; then result=back; else result=broken; fi
	echo "$reason"
fi
apt-mark hold caddy > /dev/null
echo "result=$result"
[ "$result" = updated ]
`)
}
