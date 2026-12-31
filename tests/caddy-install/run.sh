#!/bin/bash
# Installs Caddy for real, over SSH as root on this same machine. It changes
# the system, so it only runs on the throwaway machines of GitHub.
set -euo pipefail
[ "${GITHUB_ACTIONS:-}" = true ] || { echo "Only for the throwaway machines of GitHub."; exit 1; }

version=2.11.9
work=$(mktemp -d)
target=/opt/caddy-install-test

step() { printf '\n== %s\n' "$1"; }
fail() { echo "FAILED: $1"; exit 1; }

# write_config <Caddy version>
write_config() {
	cat > "$work/deploy.yaml" <<YAML
engine: ssh
release: { name: caddy-install-test, version: "1" }
ssh:
  host: 127.0.0.1
  user: root
  key_file: $work/key
  known_hosts_file: $work/known_hosts
  target_dir: $target
  layout: flat
artifacts:
  - { name: page, type: binary, source: $work/page.txt, target: page.txt }
caddy_server:
  version: "$1"
caddy:
  - remote_path: /etc/caddy/Caddyfile
    block_id: test
    block: |
      http://localhost:8099 {
        root * $target
        file_server
      }
health_check: { url: "http://localhost:8099/page.txt", timeout: 20s }
YAML
}

# must_refuse <expected text> [program]
must_refuse() {
	if "${2:-$work/coco-deploy}" deploy --config "$work/deploy.yaml" > "$work/out" 2>&1; then
		cat "$work/out"; fail "the deployment should have stopped"
	fi
	cat "$work/out"
	grep -qF -- "$1" "$work/out" || fail "expected the message: $1"
}

must_be_untouched() {
	! command -v caddy || fail "Caddy was installed"
	sudo test ! -e "$target" || fail "$target was created"
	[ ! -e /etc/apt/sources.list.d/caddy-stable.list ] || fail "the package source stayed behind"
}

caddy_process() { systemctl show -p MainPID --value caddy; }

step "Prepare"
go build -o "$work/coco-deploy" ./cmd/coco-deploy
cp -R . "$work/wrong-key"
sed -i 's/65760C51EDEA2017/0000000000000000/' "$work/wrong-key/caddy/server.go"
(cd "$work/wrong-key" && go build -o "$work/coco-deploy-wrong-key" ./cmd/coco-deploy)
echo hello > "$work/page.txt"
sudo apt-get -q update
sudo apt-get -q install -y openssh-server
sudo systemctl start ssh
ssh-keygen -q -t ed25519 -N '' -f "$work/key"
sudo mkdir -p -m 700 /root/.ssh
sudo tee -a /root/.ssh/authorized_keys < "$work/key.pub" > /dev/null
ssh-keyscan 127.0.0.1 > "$work/known_hosts" 2>/dev/null
write_config "$version"
must_be_untouched

step "Port 80 is in use: stops before any change"
sudo python3 -m http.server 80 > /dev/null 2>&1 &
sleep 2
must_refuse "port 80 or 443 is already used by"
must_be_untouched
sudo pkill -f 'http[.]server 80' # the brackets keep pkill from ending its own sudo
sleep 1

step "Wrong signing key: refused"
must_refuse "The signing key of the package source is not the one of Caddy" "$work/coco-deploy-wrong-key"
must_be_untouched

step "A version that does not exist: stops and leaves no package source"
write_config 2.11.99
must_refuse "2.11.99"
must_be_untouched

step "Caddy is missing: installs it and the page answers"
write_config "$version"
"$work/coco-deploy" deploy --config "$work/deploy.yaml"
case "$(caddy version)" in "v$version "*) ;; *) fail "wrong version: $(caddy version)" ;; esac
[ "$(systemctl is-active caddy)" = active ] || fail "Caddy does not run"
[ "$(systemctl is-enabled caddy)" = enabled ] || fail "Caddy would not start after a reboot"
[ "$(apt-mark showhold)" = caddy ] || fail "the version is not locked"
[ "$(curl -fsS http://localhost:8099/page.txt)" = hello ] || fail "the page does not answer"

step "Second deployment: Caddy is neither installed nor restarted"
before=$(caddy_process)
"$work/coco-deploy" deploy --config "$work/deploy.yaml" 2>&1 | tee "$work/out"
! grep -q installing "$work/out" || fail "Caddy was installed again"
[ "$(caddy_process)" = "$before" ] || fail "Caddy was restarted"

step "The server has a newer version: keeps it"
write_config 2.11.8
"$work/coco-deploy" deploy --config "$work/deploy.yaml" 2>&1 | tee "$work/out"
grep -q "keeps it" "$work/out" || fail "expected a note"

step "The server has an older version: stops"
write_config 99.0.0
must_refuse "older than the required 99.0.0"
[ "$(caddy_process)" = "$before" ] || fail "Caddy was restarted"

step "Caddy is stopped: stops with a clear message"
write_config "$version"
sudo systemctl stop caddy
must_refuse "is not running"

printf '\nAll cases passed.\n'
