# aic-pod

**Put a real machine behind your model.**

[![Release](https://img.shields.io/github/v/release/veypi/aic-pod?color=blue)](https://github.com/veypi/aic-pod/releases)
[![License](https://img.shields.io/badge/license-MIT-green)](LICENSE)
[![Go](https://img.shields.io/badge/go-1.27-00ADD8)](go.mod)
[![Platform](https://img.shields.io/badge/platform-macOS%20%7C%20Windows%20%7C%20Linux-lightgrey)](#)

<!-- Demo asset slot: drop your 30s GIF on this line -->

aic-pod is the device-side client of the ivec.ai platform: it connects out over NATS WebSocket
and registers the host's abilities — command execution, file operations, browser automation,
native GUI automation, ssh/scp forwarding — as tools an LLM can call. **It listens on no
local port.**

It lets a model *act* on your own machine — really run commands, really read and write files,
really drive a browser and native UI. That is why a large share of this codebase is about
keeping that power on a leash:

- **Outbound only** — no inbound listener, no public IP, no firewall holes.
- **Sandbox that fails closed** — macOS Seatbelt / Linux bubblewrap / Windows restricted token; with no usable backend the command is refused, never run bare.
- **Uniform exec admission + command policies + human approval** — every registered command passes through `exec_policy` before its implementation applies its own FS/NET/SSH policy; a no-sandbox request escalates to separate human approval.

[中文](README.md) | **English**

| Client | Form | Capabilities |
| --- | --- | --- |
| **desktop** (main product) | single-process MyGo native UI + platform WebView + execution layer | exec (uniform admission + command policies + native sandbox), fs, browser, cua (native GUI automation) |
| **cli** | single binary `aic` | exec (uniform admission + command policies + native sandbox, incl. browser/cua/ssh/scp), fs |

Device `fs`/`exec` calls go straight to the executor and file service; standalone services are
reached over [MCP connections](docs/reference/hosts-tools.md). Skills are static cloud content;
device-side browser/cua/blender behave like any other package — browser/cua are preinstalled
at pod startup (releases ship prebuilt device binaries), the rest are installed with
`commands install <id>` and started on demand.

This document describes the current unified command and policy model dated 2026-10-26.
The core migration is complete; caching, the darwin proxy and real-platform validation are
tracked in [docs/development/todo.md](docs/development/todo.md).

The browser is driven by the skill package's own service: a real Chrome with a consistent UA,
Client Hints, automation markers and window size, reusing a dedicated profile; details in
[Browser runtime](docs/guides/browser.md).

## Quick start

```bash
# 1) Get a binding credential (KEY, shown once) from https://ivec.ai
# 2) Download the client for your platform from Releases (desktop app or CLI binary)
echo "<your-key>" | aic bind   # bind the credential (written to ~/.aic/config.yaml)
aic start -foreground          # run the execution layer in the foreground: connect and take tasks
# in another terminal: bare `aic` on an interactive TTY enters the inline Agent TUI
```

```bash
# Or turn a server into an execution node with Docker
docker run -d --name aic-pod -e KEY="<your-key>" veypi/aic-pod:latest
```

## Further reading

- Documentation map: [docs/index.md](docs/index.md)
- Security model: [docs/reference/host-sandbox.md](docs/reference/host-sandbox.md)
- Architecture: [docs/architecture/overview.md](docs/architecture/overview.md) (current unified command model, 2026-10-26; remaining work in [docs/development/todo.md](docs/development/todo.md))
- Tools and MCP: [docs/reference/hosts-tools.md](docs/reference/hosts-tools.md)
- Browser/CUA runtime: [docs/guides/browser.md](docs/guides/browser.md)
- Managed SSH / git: [docs/guides/managed-ssh.md](docs/guides/managed-ssh.md), [docs/guides/managed-git.md](docs/guides/managed-git.md)
- Build and release: [docs/guides/release.md](docs/guides/release.md)
- Release history: [CHANGELOG.md](CHANGELOG.md)

## Configuration

CLI and desktop share the `~/.aic` state root. `global_config.yaml` stores device-local settings
and the selected server; `servers/<key>/config.yaml` stores that server's host, device credential
and grants. Switching servers never carries credentials or permissions across platforms. A legacy
single `config.yaml` is migrated at startup.

`vigo/flags` loads the global layer with `LoadCfg`, overlays the server layer with `ApplyCfg`, then
applies environment and CLI values. Precedence is **explicit flag > environment > server config >
global config > struct default**.

Reading is tolerant: unknown fields are ignored, a bad field falls back to its default while
the rest are kept, and if the file is unreadable or the YAML is broken the client starts on
defaults and you can still repair it with `aic config get|set`. Reading never rewrites the
file — only saving does. The settings surface (`aic config`) shares `flags`' parsing and
atomic writes and only adds business validation of device parameters.

| Environment variable | CLI flag | Config key | Default | Meaning |
| --- | --- | --- | --- | --- |
| `KEY` | `-key` | `key` | | Binding credential (required); obtained from the ivec.ai platform |
| `HOST` | `-host` | `host` | `https://ivec-ai.com` | Platform endpoint (may carry a path prefix, e.g. `http://127.0.0.1:4000/rses/aiv`; the NATS endpoint is derived from it) |
| `WORK_DIR` | `-work_dir` | `work_dir` | system temp dir | Working directory for command execution |
| `EXEC_TIMEOUT` | `-exec_timeout` | `exec_timeout` | `30m` | Background execution timeout |
| `HOME_PATH` | `-home_path` | `home_path` | `/` | Default page the desktop client opens (path after the host, e.g. `/`, `/a`) |
| `EXEC_POLICY` | `-exec_policy` | `exec_policy` | `open` | Uniform admission stance for every registered command; a denial prevents the implementation from being called |
| `FS_POLICY` | `-fs_policy` | `fs_policy` | `deny` | Default file-write stance for vbox-backed commands: `deny` (built-in roots + `fs_allow` only) or `open` (everything except `fs_deny`) |
| `FS_DENY` / `FS_ALLOW` | `-fs_deny` / `-fs_allow` | `fs_deny` / `fs_allow` | — | Path globs to deny / explicitly allow (an allow can override a deny; a bare path covers its subtree, globs match exactly) |
| `NET_POLICY` | `-net_policy` | `net_policy` | `open` | Network stance for vbox-backed commands and the Pod `curl` command: `open` or `deny`; each path enforces it independently without `tool:` |
| `NET_DENY` / `NET_ALLOW` | `-net_deny` / `-net_allow` | `net_deny` / `net_allow` | — | Egress targets `host:port` to deny / allow (target matching uses level + original order; `localhost:*` is built in) |
| `NET_UPSTREAM_PROXY` | `-net_upstream_proxy` | `net_upstream_proxy` | — | Explicit `http://`, `socks5://` or `socks5h://` upstream for the darwin deny egress proxy; included in netKey, never inherited from host proxy env |
| `SSH_POLICY` | `-ssh_policy` | `ssh_policy` | `deny` | Target stance for Pod `ssh/scp/sftp` commands: `deny` or `open`; does not constrain `/bin/ssh` |
| `SSH_DENY` / `SSH_ALLOW` | `-ssh_deny` / `-ssh_allow` | `ssh_deny` / `ssh_allow` | — | Pod SSH command targets `host[:port]` to deny / allow; see the permission doc for matching semantics |
| `NO_SANDBOX` | `-no_sandbox` | `no_sandbox` | `false` | Hidden: skip the exec sandbox globally (equivalent to giving up process-level isolation; use with care; config file/flag/env only) |

> Uniform exec admission, fs/net/ssh configuration ownership, built-in roots and session-scoped
> temporary grants are documented in [docs/reference/host-sandbox.md](docs/reference/host-sandbox.md).

Nothing is exposed on a local port. CLI reads and writes layered config through `aic config
get|set` / `aic bind|unbind` (JSON and credentials over stdin/stdout); desktop uses the same files
through native MyGo settings. Local setting changes restart the execution layer to take effect.

## Security model

Host capabilities are separated into three boundaries:

- **Uniform command admission**: every registered command passes through vsh's `exec_policy`;
  a denial prevents the implementation from being called.
- **Command-owned policies**: vbox-backed commands use FS/NET, Pod `curl` uses NET, and Pod SSH
  commands use SSH. Built-in roots cover the workspace, session directory and system temp;
  session grants can be made permanent.
- **Native-process sandbox**: vbox-backed commands use macOS Seatbelt / Linux bubblewrap /
  Windows restricted tokens to enforce FS/NET, with environment scrubbing and resource limits.
  With no usable backend or an unsupported policy, the dependent command **fails closed** — no
  dropped rules, rerouting or unrelated command outage.

A request may ask for `nosandbox` only through explicit human approval; an ordinary approval
does not itself waive the sandbox. Uniform exec admission and command-owned policies remain
in force, with no SSH/Git-specific exception.

## CLI

### Install

Download the binary for your platform from [Releases](https://github.com/veypi/aic-pod/releases) and put it in `PATH`.

### Usage

```bash
aic                                  # interactive TTY = inline Agent TUI; non-interactive = start (not foreground)
aic agent [-agent <id>]              # terminal Agent (inline TUI; device credential + /api/ai + SSE streaming)
aic start [-foreground]              # start the execution layer (systemd/launchd when managed; else needs -foreground)
aic stop                             # stop the execution layer (service manager, or SIGTERM to the state.json pid)
aic restart [-foreground]            # restart the execution layer
aic status                           # execution-layer status (version/managed/connection/work dir; never prints the credential)
aic config get | config set          # read/write local settings (JSON over stdin/stdout)
aic bind | unbind                    # bind/unbind platform credentials (credentials over stdin)
aic version                          # client version
aic -key "<key>"                     # temporary override
# all flags: aic -h
```

The inline Agent TUI uses Bubble Tea v2 (no full-screen AltScreen; conversation stays in native terminal scrollback):
`Enter` sends, `Shift+Enter` / `Ctrl+J` / `Alt+Enter` inserts a newline, with multiline bracketed paste and `Up`/`Down` input history.
`/agents` and `/sessions` open arrow-key/filter pickers when given no argument, `/model` sets the model, `/help` lists commands.
`Ctrl-C` stops the current run while active and exits when idle (`Esc` also stops the active run). Non-TTY stdin/stdout uses plain text and exits after input EOF once the queue drains.

**Bare `aic` no longer blocks in the foreground.** Managed units (systemd unit / launchd plist)
and Docker must use the explicit `aic start -foreground` (the service main process must stay in
the foreground); install.sh rewrites a bare `ExecStart=<bin>` in an old unit into that explicit
form on upgrade. `start` refuses when an execution-layer instance is already alive (pid liveness
plus executable-name check), and `stop` never signals a pid whose identity is unverified.

Temporary flags (`-host` / `-key` / `-work_dir` / `-exec_timeout` / `-home_path`, or the matching
environment variables) affect only that run; **to make something permanent edit
`~/.aic/global_config.yaml` or the selected server config** (or use `aic config set` / desktop
settings, then restart the execution layer).

### Running in the background (macOS/Linux)

Recommended: let install.sh manage it (Linux `AIC_SERVICE=1` → systemd; macOS → launchd
LaunchAgent). Manual backgrounding: `nohup aic start -foreground > aic.log 2>&1 &` (the CLI
itself does not daemonize).

## Docker

### Build and push

```bash
make docker-build        # build linux/amd64 and the image → veypi/aic-pod:latest
make docker-build-arm64  # build linux/arm64 and the image
make docker-push         # push to Docker Hub
```

### Run

```bash
# minimal
docker run -d --name aic-pod -e KEY="<key>" veypi/aic-pod:latest

# full
docker run -d \
  --name aic-pod \
  --restart unless-stopped \
  -e KEY="<key>" \
  -e WORK_DIR=/workspace \
  -e EXEC_TIMEOUT=30m \
  -e HOST=https://ivec-ai.com \
  -v /host/workspace:/workspace \
  veypi/aic-pod:latest
```

| Docker option | Meaning |
| --- | --- |
| `--restart unless-stopped` | restart the container automatically after exit |
| `-v /host:/workspace` | mount a host directory as the command working directory |
| `-e KEY` | required; the binding credential from the ivec.ai platform |

### Logs

```bash
docker logs -f aic-pod
```

## Browser / CUA

browser and cua are ordinary skill packages (same shape as third-party ones), preinstalled by
the Pod at startup: releases ship prebuilt `bin/<name>` binaries, so neither `commands install`
nor a Go toolchain is needed. They register as vsh root commands; the first call starts them
lazily while later calls share the connection.

- `browser` — a Go service inside the package; it ships its own Chrome and drives it over CDP.
  Tool surface: `targets` / `attach` / `navigate` / `snapshot` / `click` / `fill` / `screenshot` …;
  the live view rides the package's `browser:view` stream channel.
- `cua` — launches the official `cua-driver mcp` for permissions and input, while the separate
  `cua_cast` service streams the primary desktop as H.264 over `cua_cast:view`. Windows uses DXGI
  `ddagrab`, macOS uses `avfoundation`, and the browser decodes with WebCodecs; screenshot polling
  has been removed. During the test phase FFmpeg must be available on PATH.

Desktop embeds CUA launchers and the official driver; browser Chrome discovery is documented in
the package manual. Standalone CLI ships device launchers, while upstream runtimes are installed
as described by each package.

```sh
browser                            # tool directory
browser targets --json
browser navigate --url https://example.com --json
cua                                # tool directory
```

## Build

A plain `go build ./cmd/aic` / `go run ./cmd/aic` includes native execution, the file service and
service registration (MCP). The Pod embeds only the content of the official preinstalled
packages (browser/cua), versioning them onto the device at startup and laying down the
prebuilt `bin/<name>` programs shipped with the release; other skill packages keep their
manifests and program source in the aic-skills repo and run after a device-side
`commands install <id>`. Desktop builds embed CUA launchers and the official driver into the
single-process application.

Artifacts: desktop is a MyGo application; the CLI is `aic-cli-*`.

```bash
make                            # cli for the current platform → dist/aic-cli-<os>-<arch>
make cli-all                    # cli for all platforms (linux/darwin/windows × amd64/arm64)
make mygo-darwin-arm64          # desktop for macOS → .app + DMG
make mygo-windows-amd64         # desktop for Windows, pure GUI single exe
make mygo-linux-amd64           # desktop for Linux → tar.gz / deb / rpm
make docker-build               # build the cli and the Docker image
make docker-push                # push the image
make release                    # full local build + gh release create (needs every platform toolchain)
make clean                      # clean up
```

Before packaging, desktop builds the CUA launchers and syncs cua-driver (`build/cua.json` pins
version and SHA-256). Generated files under `core/cuares/embed/<platform>` are embedded into the
app. On an offline or restricted network use
`node build/scripts/sync-cua.mjs --asset <downloaded asset>`.

**Release flow**: pushing a `v*` tag triggers CI (`.github/workflows/build.yml`), which builds
desktop and CLI for every platform and creates a GitHub Release. Versions come from `git describe`
and are injected into CLI builds and `mygo build -version`; `core/cfg/config.go` and `mygo.json`
are development fallbacks only.

Requirements: Go, Node 22+ (CUA resource sync), `go-winres` (Windows CLI resources).

## License

MIT — see [LICENSE](LICENSE).
