# coco-deploy

A YAML-driven, engine-pluggable deployment tool and Go library. Define your deploy once in a YAML file and run it with the `coco-deploy` executable, or drive it programmatically from any Go application.

## The executable

A project only provides its configuration and its secrets. It does not have to build anything:

```
deploy/
  prod/deploy.yaml     # what goes where
  secrets/             # keep it out of Git
```

```bash
coco-deploy validate --config deploy/prod/deploy.yaml   # checks the file, connects to nothing
coco-deploy deploy   --config deploy/prod/deploy.yaml
coco-deploy status   --config deploy/prod/deploy.yaml
coco-deploy rollback --config deploy/prod/deploy.yaml
```

| Command | Result |
|---|---|
| `make build` | `bin/coco-deploy` for this computer |
| `make release` | `release/` with the executables for macOS and Linux (arm64 and amd64) and `checksums.txt` |

To publish a version, run `make release`, create the release on GitHub, and attach all files from `release/`.
Whoever downloads an executable compares it with `checksums.txt` before starting it.

## Use as a library

```bash
go get github.com/a-digi/coco-deploy
```

## Quick start

Write a `deploy.yaml`:

```yaml
engine: ssh

ssh:
  host: app.example.com
  user: deploy
  key_file: ~/.ssh/id_ed25519
  target_dir: /opt/myapp

release:
  name: myapp
  version: "1.0.0"

artifacts:
  - name: server-binary
    type: binary
    source: ./bin/myapp
    target: bin/myapp
    mode: "0755"

processes:
  - name: myapp.service
    restart: stop-start

health_check:
  url: https://app.example.com/healthz
  timeout: 60s
```

To drive a deploy from your own Go program instead of the executable:

```go
package main

import (
    "github.com/a-digi/coco-deploy/config"
    "github.com/a-digi/coco-deploy/runner"
    _ "github.com/a-digi/coco-deploy/engine/ssh"
)

func main() {
    f, _ := config.Load("deploy.yaml")
    eng, rel, _ := f.Build(versionStamp())
    defer eng.Close()

    r := &runner.Runner{Engine: eng}
    r.Deploy(context.Background(), rel)
}
```

See [`examples/example.yaml`](examples/example.yaml) for a fully annotated configuration.

## CLI subcommands

| Subcommand | Description |
|---|---|
| `deploy` | Run the full lifecycle (default) |
| `status` | Show what is currently deployed on the target |
| `rollback` | Go back to the release that ran before the current one, and restart the processes |
| `validate` | Parse and validate the YAML without connecting |
| `caddy-upgrade` | Update the Caddy of the server (see below) |

## Deploy lifecycle

```
pre_deploy hooks  →  caddy_server:  →  Preflight  →  UploadArtifacts  →  RenderEnv
    →  StartProcesses  →  caddy:  →  HealthCheck  →  post_deploy hooks
```

On any failure up through `HealthCheck` the engine's `Rollback` is called automatically (disable with
`--no-rollback`), and the previous Caddy entries come back too. A failure in the `caddy:` phase is
reported, but the health check still decides: a healthy release stays, an unhealthy one is rolled
back. A failure in `post_deploy` hooks is reported and does **not** roll back.

## SSH engine

The SSH engine deploys over SSH + SFTP and manages systemd units.

```yaml
ssh:
  host: app.example.com       # required
  user: deploy                # required
  target_dir: /opt/myapp      # required, must be absolute
  port: 22                    # default 22
  key_file: ~/.ssh/id_ed25519 # key auth; falls back to SSH agent
  password: env:DEPLOY_PASS   # password auth (supports secret schemes)
  known_hosts_file: ~/.ssh/known_hosts  # set to "insecure" to skip verification
  sudo: false                 # prepend sudo to remote commands
  keep_releases: 5            # prune old releases after deploy (0 = disabled)
  connect_timeout: 15s
  layout: capistrano          # "capistrano" (default) or "flat"
```

**Layouts:**

- `capistrano` — each deploy lands in `releases/<stamp>/`, an atomic `current` symlink swap activates it, rollback restores the previous symlink instantly. Each release notes in `.previous-release` which one ran before it, so `coco-deploy rollback` skips releases that failed. It does not change Caddy entries, `shared/` or files with an absolute target.
- `flat` — artifacts overwrite their declared targets in place. No release history, no rollback.

**Target directory structure (capistrano):**

```
/opt/myapp/
  releases/
    20260424T120000Z-abc123/
    20260424T123412Z-def456/
  current -> releases/20260424T123412Z-def456
  shared/
    .env
```

## Artifact types

| Type | Transport |
|---|---|
| `binary` | Single file upload via SFTP, optional `pre_deploy` / `post_deploy` remote hooks |
| `directory` | Tar-streamed in a single SSH round-trip |
| `archive` | Single file upload (tar/zip — extraction is the operator's hook) |
| `image` | Not supported by the SSH engine |

## Secret schemes

Secret schemes can be used in `env:` values and `ssh.password`:

| Scheme | Example | Resolves to |
|---|---|---|
| _(none)_ | `myvalue` | The literal string |
| `literal:` | `literal:myvalue` | The literal string after the prefix |
| `env:` | `env:DATABASE_URL` | The value of `$DATABASE_URL` in the operator's shell |
| `file:` | `file:./secrets/key` | Contents of the file (trailing newline stripped) |

```yaml
env:
  DB_URL:     env:DATABASE_URL
  SECRET_KEY: file:./secrets/app.key
  APP_ENV:    literal:production
```

## Hooks

**Local hooks** (`hooks:`) run on the operator's machine via `/bin/sh -c` before and after the deploy:

```yaml
hooks:
  pre_deploy:
    - make build
    - make test
  post_deploy:
    - ./scripts/notify-slack.sh
```

**Remote hooks** (`remote_hooks:`) run on the target via the open SSH session:

```yaml
remote_hooks:
  pre_deploy:
    - systemctl stop myapp.service || true
  post_deploy:
    - systemctl status myapp.service
```

## Packages

| Package | Description |
|---|---|
| `engine` | `Engine` interface, `Release` types, `Register`/`Build` registry |
| `engine/ssh` | SSH + SFTP engine; import for side-effect registration |
| `runner` | Lifecycle orchestrator; drives any registered engine |
| `config` | YAML parser; produces a `File` ready to `Build()` into a `Release` |
| `secrets` | `literal:` / `env:` / `file:` secret resolver |
| `enginetest` | In-memory mock engine for use in tests |
| `caddy` | Optional check and installation of Caddy, and its site entries (see below) |

## Install Caddy if it is missing

```yaml
caddy_server:
  version: "2.11.9"
```

Optional. Without this section, the Caddy on the server is not looked at. With it, this happens before
anything else is changed on the server:

| On the server | Result |
|---|---|
| No Caddy | installs exactly this version |
| The same version | continues |
| A newer version | continues with a note |
| An older version | stops; only `coco-deploy caddy-upgrade` updates it |
| Caddy is stopped, or its version cannot be read | stops |
| Port 80 or 443 is used by another program | stops |

Caddy comes from its official package source, for Debian and Ubuntu with systemd, and needs root. The
fingerprint of the signing key is fixed in `caddy/server.go`; another key is refused. The version is
locked with `apt-mark hold`, so `apt upgrade` does not change it. **Security updates of Caddy therefore
do not come by themselves.** If a later step of the deploy fails, the installed Caddy stays.

### Update Caddy

Raise `caddy_server.version`, then run `coco-deploy caddy-upgrade --config deploy/prod/deploy.yaml`:

1. It names the old and the new version and **all** sites on the server, and asks.
2. It downloads both versions and checks the server's Caddyfile with the new one. If that fails, nothing
   is updated.
3. It installs the new version and restarts Caddy. All sites are briefly unreachable.
4. It asks every site on the server itself, before and after. If one that answered before gives no answer
   or an error (5xx) afterwards, the old version is installed again.

Once step 3 has started, the server finishes it alone, even if the connection breaks. It works for a Caddy
that was installed as a package and uses `/etc/caddy/Caddyfile`. It never goes back to an older version on
request. A new version can behave differently although the Caddyfile is valid, so try it locally first.

`tests/caddy-install/run.sh debian:13` tries all of this on a throwaway server in Docker. GitHub runs it for
Debian and Ubuntu after each push to `main`.

## Caddy Server config attachment

`caddy:` lets a deploy attach one or more site blocks to a remote Caddyfile, without ever touching
config that's already there:

```yaml
caddy:
  - remote_path: /etc/caddy/Caddyfile
    block_id: myapp                   # sentinel identity — stable across deploys
    block: |
      myapp.example.com {
        reverse_proxy localhost:8080
      }
    reload_command: "systemctl reload caddy"   # optional; this is the default
```

For each entry, `Ensure` fetches the remote file (a missing file is treated as empty, not an error)
and reconciles `block` against it:

1. **A previously-managed block** — a `# >>> coco-deploy:<block_id> BEGIN ... END` sentinel comment
   already wrapping this `block_id`. If its content differs from `block`, it's replaced in place
   (still sentinel-wrapped). If identical, nothing happens.
2. **An unmanaged block for the same site** — an existing, hand-configured `<address> {...}` block
   (matched on the site address, the text before `block`'s first `{`) that coco-deploy never wrote.
   If its content differs from `block`, it's replaced in place and becomes sentinel-wrapped from then
   on. If it's already identical, it's left **completely untouched — not even wrapped** — this is the
   "if it's already there, don't touch it" case, and it's what production actually looked like the
   first time this ran: the site was already hand-configured, so a naive sentinel-only check couldn't
   recognize it and tried to append a duplicate, which `caddy validate` correctly rejected.
3. **Neither exists** — the block is appended at the end, sentinel-wrapped.

Whenever a write does happen: `Ensure` takes a timestamped backup (`<remote_path>.bak.<unix-ts>`)
first, writes the reconciled content, runs `caddy validate --config <remote_path>`, and only on
success runs `reload_command`. A validate failure restores the previous content (or removes the file if
there was none) and returns an error without reloading.

Several entries belong together: if one fails, the entries before it are taken back as well. A Caddyfile
that somebody else changed during the deploy is never overwritten on the way back, only reported.

This is not a new `engine.Engine` — it's an independent phase that runs before `HealthCheck`, because
the checked address often exists only once its entry is there. It works by composing with whichever engine is active. An engine opts in by implementing:

```go
type caddyTransportProvider interface {
    CaddyTransport() (caddy.Transport, error)
}
```

The SSH engine implements this by handing back its own already-open connection (no second SSH
handshake). Declaring a `caddy:` block against an engine that doesn't implement this interface is a
deploy-time error, not a silent no-op.

## Writing a custom engine

Implement `engine.Engine`, then self-register:

```go
package myengine

import (
    "gopkg.in/yaml.v3"
    "github.com/a-digi/coco-deploy/engine"
)

func init() {
    engine.Register("myengine", func(raw *yaml.Node, ctx engine.BuildContext) (engine.Engine, error) {
        var cfg Config
        raw.Decode(&cfg)
        return &Engine{cfg: cfg}, nil
    })
}
```

Import the package for its side effects in your binary:

```go
import _ "yourmodule/myengine"
```

The YAML discriminator `engine: myengine` now resolves to your implementation.

## Testing with enginetest

```go
import "github.com/a-digi/coco-deploy/enginetest"

eng := &enginetest.Engine{}
r := &runner.Runner{Engine: eng}
r.Deploy(ctx, rel)

// Assert the lifecycle ran in order.
fmt.Println(eng.CallsCopy())
// [Preflight UploadArtifacts RenderEnv StartProcesses HealthCheck]

// Inject failures.
eng2 := &enginetest.Engine{FailUploadArtifacts: errors.New("sftp down")}
```
