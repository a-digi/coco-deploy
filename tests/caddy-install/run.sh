#!/bin/bash
# Installs and updates Caddy for real, over SSH, on a throwaway server in Docker.
# Usage: tests/caddy-install/run.sh debian:13
set -euo pipefail

system=${1:?Name a system, for example debian:13}
version=2.11.9
target=/opt/caddy-install-test
server=coco-deploy-caddy-install
here=$(cd "$(dirname "$0")" && pwd)
work=$(mktemp -d)
current_step=Prepare
reason="a command failed"
: > "$work/out"

finish() {
	status=$?
	if [ "$status" -ne 0 ]; then
		on_server journalctl --no-pager -n 20 -u caddy || true
		# GitHub shows this line on the public page of the run.
		echo "::error::$system, $current_step: $reason%0A$(tail -n 8 "$work/out" | awk '{ printf "%s%%0A", $0 }')"
	fi
	docker rm -f "$server" > /dev/null 2>&1 || true
	docker rmi "$server" > /dev/null 2>&1 || true
	rm -rf "$work"
}
trap finish EXIT

step() { current_step=$1; printf '\n== %s\n' "$1"; }
fail() { reason=$1; echo "FAILED: $1"; exit 1; }
on_server() { docker exec "$server" "$@"; }

# write_config <Caddy version>
write_config() {
	cat > "$work/deploy.yaml" <<YAML
engine: ssh
release: { name: caddy-install-test, version: "1" }
ssh:
  host: 127.0.0.1
  port: 2222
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

must_deploy() {
	"$work/coco-deploy" deploy --config "$work/deploy.yaml" > "$work/out" 2>&1 || { cat "$work/out"; fail "the deployment failed"; }
	cat "$work/out"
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
	if on_server sh -c 'command -v caddy'; then fail "Caddy was installed"; fi
	if on_server test -e "$target"; then fail "$target was created"; fi
	if on_server test -e /etc/apt/sources.list.d/caddy-stable.list; then fail "the package source stayed behind"; fi
}

caddy_process() { on_server systemctl show -p MainPID --value caddy; }

step "Prepare"
cd "$here/../.."
go build -o "$work/coco-deploy" ./cmd/coco-deploy
mkdir "$work/wrong-key" "$work/image"
cp -R go.mod go.sum caddy cmd config engine runner secrets "$work/wrong-key/"
sed 's/65760C51EDEA2017/0000000000000000/' caddy/server.go > "$work/wrong-key/caddy/server.go"
(cd "$work/wrong-key" && go build -o "$work/coco-deploy-wrong-key" ./cmd/coco-deploy)
echo hello > "$work/page.txt"
ssh-keygen -q -t ed25519 -N '' -f "$work/key"
cp "$here/Dockerfile" "$work/key.pub" "$work/image/"
docker build -q --build-arg SYSTEM="$system" -t "$server" "$work/image"
docker run -d --name "$server" --privileged -e container=docker --tmpfs /run --tmpfs /run/lock \
	-p 127.0.0.1:2222:22 -p 127.0.0.1:8099:8099 "$server" > /dev/null
for _ in $(seq 1 30); do
	ssh-keyscan -p 2222 127.0.0.1 > "$work/known_hosts" 2> /dev/null || true
	[ ! -s "$work/known_hosts" ] || break
	sleep 1
done
[ -s "$work/known_hosts" ] || fail "the server does not answer over SSH"
write_config "$version"
must_be_untouched

step "Port 80 is in use: stops before any change"
on_server systemd-run --unit=port-user python3 -m http.server 80
sleep 2
must_refuse "port 80 or 443 is already used by"
must_be_untouched
on_server systemctl stop port-user

step "Wrong signing key: refused"
must_refuse "The signing key of the package source is not the one of Caddy" "$work/coco-deploy-wrong-key"
must_be_untouched

step "A version that does not exist: stops and leaves no package source"
write_config 2.11.99
must_refuse "2.11.99' for 'caddy' was not found"
must_be_untouched

step "Caddy is missing: installs it and the page answers"
write_config "$version"
must_deploy
case "$(on_server caddy version)" in "v$version "*) ;; *) fail "wrong version" ;; esac
[ "$(on_server systemctl is-active caddy)" = active ] || fail "Caddy does not run"
[ "$(on_server systemctl is-enabled caddy)" = enabled ] || fail "Caddy would not start after a reboot"
[ "$(on_server apt-mark showhold)" = caddy ] || fail "the version is not locked"
[ "$(curl -fsS http://localhost:8099/page.txt)" = hello ] || fail "the page does not answer"

step "Second deployment: Caddy is neither installed nor restarted"
before=$(caddy_process)
must_deploy
if grep -q installing "$work/out"; then fail "Caddy was installed again"; fi
[ "$(caddy_process)" = "$before" ] || fail "Caddy was restarted"

step "The server has a newer version: keeps it"
write_config 2.11.8
must_deploy
grep -q "keeps it" "$work/out" || fail "expected a note"

step "The server has an older version: stops"
write_config 99.0.0
must_refuse "older than the required 99.0.0"
[ "$(caddy_process)" = "$before" ] || fail "Caddy was restarted"

step "Caddy is stopped: stops with a clear message"
write_config "$version"
on_server systemctl stop caddy
must_refuse "is not running"
on_server systemctl start caddy

# upgrade <answer>
upgrade() { echo "$1" | "$work/coco-deploy" caddy-upgrade --config "$work/deploy.yaml" > "$work/out" 2>&1; }
must_not_upgrade() {
	if upgrade yes; then cat "$work/out"; fail "the update should have stopped"; fi
	cat "$work/out"
	grep -qF -- "$1" "$work/out" || fail "expected the message: $1"
	must_run "$old"
}
must_run() {
	case "$(on_server caddy version)" in "v$1 "*) ;; *) fail "expected Caddy $1" ;; esac
	[ "$(on_server systemctl is-active caddy)" = active ] || fail "Caddy does not run"
	[ "$(on_server apt-mark showhold)" = caddy ] || fail "the version is not locked"
	[ "$(curl -fsS http://localhost:8099/page.txt)" = hello ] || fail "the page does not answer"
	if on_server sh -c 'ls -d /var/tmp/coco-deploy-caddy.*' 2> /dev/null; then fail "the download stayed behind"; fi
}

step "Update: go to an older version for the next cases"
old=2.11.8
on_server apt-get -q install -y --allow-downgrades --allow-change-held-packages "caddy=$old" > "$work/out" 2>&1
on_server apt-mark hold caddy
on_server systemctl restart caddy
sleep 2
must_run "$old"

step "Update: the answer is no"
if upgrade no; then fail "the update should have stopped"; fi
cat "$work/out"
grep -q "localhost (8099)" "$work/out" || fail "the site is not named"
must_run "$old"

step "Update: the Caddyfile on the server is broken"
on_server cp -p /etc/caddy/Caddyfile /root/Caddyfile
on_server sh -c 'echo "broken {" >> /etc/caddy/Caddyfile'
must_not_upgrade "does not accept /etc/caddy/Caddyfile"

step "Update: only the full check finds the mistake"
on_server sh -c 'cp /root/Caddyfile /etc/caddy/Caddyfile; printf "\nhttps://localhost:8443 {\n\ttls /missing.pem /missing.key\n}\n" >> /etc/caddy/Caddyfile'
must_not_upgrade "nothing was updated"
on_server cp -p /root/Caddyfile /etc/caddy/Caddyfile

step "Update: the new version does not start, the old one comes back"
on_server mkdir -p /etc/systemd/system/caddy.service.d
on_server sh -c 'printf "[Service]\nExecStartPre=/bin/sh -c \"! caddy version | grep -q v'"$version"'\"\n" > /etc/systemd/system/caddy.service.d/test.conf'
on_server systemctl daemon-reload
must_not_upgrade "the old version $old is running again"
on_server rm -r /etc/systemd/system/caddy.service.d
on_server systemctl daemon-reload

step "Update: works"
upgrade yes || { cat "$work/out"; fail "the update failed"; }
cat "$work/out"
must_run "$version"

step "Update: nothing to do"
upgrade yes || { cat "$work/out"; fail "the command failed"; }
grep -q "nothing to do" "$work/out" || fail "expected a note"

printf '\nAll cases passed on %s.\n' "$system"
