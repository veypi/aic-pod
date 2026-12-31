# aic-pod

**Put a real machine behind your model.**

[中文](README.md) | **English**

[![Release](https://img.shields.io/github/v/release/veypi/aic-pod?color=blue)](https://github.com/veypi/aic-pod/releases)
[![License](https://img.shields.io/badge/license-MIT-green)](LICENSE)
[![Go](https://img.shields.io/badge/go-1.27-00ADD8)](go.mod)

aic-pod is the device-side client repository of the AIC platform. It connects **out** over NATS WebSocket (and optional WebRTC direct links) and exposes host capabilities — command execution, filesystem access, browser automation, native GUI automation, SSH/SCP — plus device services to models. **It listens on no local management port.**

Letting a model act on real machines demands hard boundaries. This repository is built around three rules:

- **Outbound only**: no inbound management listener, no public IP, no firewall holes.
- **Fail-closed sandbox**: macOS Seatbelt / Linux bubblewrap / Windows restricted token & ACLs. When no usable backend exists or a policy cannot be fully enforced, **process launch is refused — never run bare** (explicit higher-level owner rules can override).
- **Uniform exec admission + command-owned policies + human approval**: registered commands pass Pod's `exec_policy`, physical commands pass the same rules at execution time; FS/NET/SSH policies are enforced by their respective command implementations; rule changes (`grant`) and requested `nosandbox` require an approved request context.

## Client forms

| Client / form | Packaging & location | Execution model & capabilities |
| --- | --- | --- |
| **Desktop** (macOS arm64 / Windows amd64 / Linux amd64) | Single-process MyGo native login/settings/tray + platform WebView + in-process execution layer | Full `vsh` scripts, `fs`, preinstalled `browser` / `cua` (Desktop embeds prebuilt binaries and pinned cua-driver), native Bluetooth Nearby discovery/configuration |
| **CLI / Docker / background service** | Single binary `aic` (`cmd/aic`) or container image | `vsh` execution, `fs`, MCP/device package commands, SSH/curl policies; pure CLI embeds package content only and **ships no prebuilt device binaries** |
| **iOS / HarmonyOS App** | Native shell (`mobile/`) + hidden WebView running shared JS Host (`mobile/host-runtime`) | Top-level Host (`exec_lang: "js"`): async JS scripts in a QuickJS WASM sandbox, native calendar methods, sandboxed native `fs` (five `Method="text"` actions). Same lifecycle as the App — no background-online guarantee |
| **ESP32-S3 firmware** | `esp/` (pure C11 core + ESP-IDF components, standalone firmware project) | NimBLE BLE provisioning (outer protocol `aic_nearby/1`) + NATS single-command execution (`sysinfo`, `board`, `voice`, etc.) + native Realtime voice; no shell pipes, advertises `fs.actions:[]` |

Notes:

- Device `fs` / `exec` go directly to the executor and filesystem service; MCP services are adapted into vsh root commands via the unified `commands` surface — there is no standalone `mcp` root command.
- Core vsh command set = vsh default builtins + four pure-Go extensions (`jq`, `awk`, `html-to-markdown`, `vhtml` template checking with an embedded goja compiler core — no Node needed). Platform commands such as `commands`, `ssh`/`scp`/`sftp`, `grant`, `bg`, `pull`, `push`, `open` are registered per client.

## Upgrade & protocol compatibility (important)

The current release line (`v0.14.0`) **unifies protocol labels without a compatibility layer**. Three distinct identifiers must not be confused (full field/constant definitions: [docs/reference/hosts-tools.md](docs/reference/hosts-tools.md)):

1. **Tool envelope label `ToolProtocol` (currently `"aic/1"`)**: shared by NATS inner `Request.protocol` and `Response.protocol`, RTC tool frames, HTTP proxy and Web UI; the NATS HMAC domain prefix is `"aic/1\n"`. Legacy `"hosts_nats/3"` / `"hosts_rtc/3"` tags and `NatsProtocol`/`RtcProtocol` constants are removed. The RTC DataChannel label remains `aic-tools` (channel name, not envelope `protocol`).
2. **Access protocol version gate (CONNECT `name` + full version label)**: `ConnectProtocolVersion` stores the full label (currently `"aic/1"`; future minimum e.g. `"aic/1.1"`). Clients send CONNECT `name = "<label>/<instance>"` (currently `aic/1/<host_id>`). The server compares dot-separated numeric parts after stripping `aic/` and requires `client >= min`: when min becomes `"aic/1.1"`, `aic/1` clients are rejected while `aic/1.1` / `aic/1.2` connect and keep using family envelope `ToolProtocol = "aic/1"` for interoperability. `client_version` is display-only (`MinPodVersion` removed).
3. **Nearby BLE outer provisioning protocol renamed `aic_nearby/1`**: outer local BLE `hello`/`apply`/`relay` frames carry `protocol: NearbyProtocol = "aic_nearby/1"` (was `hosts_nearby/1`). Relayed inner tool requests/responses still use `ToolProtocol` (`"aic/1"`).

**Upgrade discovery and rollout order**:

- **Upgrade clients before switching the backend**: official Pod `v0.13.4` and earlier fail the new gate/envelope checks. **NATS brokers mask custom auth errors as `Authorization Violation`**, so clients query public unauthenticated `GET /api/link/protocol` (returns full label `{"min_protocol_version":"aic/1"}`) and compare locally. Only when the min label is valid and local version is below it: Go Pod writes `last_error` and stops reconnecting (`protocolBlocked`, cleared on process restart), mobile JS Host sets `upgrade_required` and stops (cleared on next `start()`), and ESP enters `AIC_CLIENT_UPGRADE_REQUIRED` with a 60s low-frequency re-probe loop. Malformed labels or probe failures fall back to normal auth retry.
- **Web caches must be refreshed too**: Web `ui/hosts` and the browser skill UI now check for `"aic/1"`. Stale CDN/browser-cached JS would still send or expect legacy tags — run edge cache refresh tests and verify edge nodes after deployment, and hard-refresh stale pages.
- **Different upgrade carriers**: Desktop / CLI via GitHub Releases or source builds; iOS / HarmonyOS require reinstalling the App (bundled `mobile-host.html` is already rebuilt); ESP32 requires rebuilding and flashing firmware. No legacy compatibility fallback is provided.

## Skill packages and preinstall model

Skill packages and manuals live in [`aic-skills`](https://github.com/veypi/aic-skills). A device package's root `manifest.json` declares commands and RTC byte streams under `host`:

- `browser` and `cua` are **preinstalled at Pod startup**: Desktop releases embed prebuilt `bin/browser`, `bin/cua`, `bin/cua_cast`, macOS native capture `bin/cua_sck` and the pinned cua-driver (version + SHA-256 locked in `build/cua.json`). Pure CLI lays down package content only; you supply or build programs per package manual.
- `blender` and third-party packages are installed with `commands install <id>`, started lazily and reclaimed after `idle_timeout`.
- RTC stream labels follow `<alias>:<stream>` from the manifest: e.g. `browser:view`, `cua_cast:view` (H.264/HEVC video) and `cua_cast:control` (quality/multi-display/input control). Pod relays opaque bytes and never parses package business frames.

See the [Browser / CUA / Blender package guide](docs/guides/browser.md).

## Quick start (CLI / Docker)

### Local CLI

```bash
# 1) Get a device credential KEY (<host_id>.<4-segment credential>) from the platform device page
# 2) Download the aic binary from Releases into PATH, or build: go build -o aic ./cmd/aic
echo "<your KEY>" | ./aic bind      # write the current server-layer config
./aic start -foreground            # start execution layer in foreground and connect
```

In another terminal run `./aic` (bare `aic` on an interactive TTY enters the inline Agent TUI) or `./aic agent`. For unmanaged background execution use your OS service manager (systemd/launchd) with explicit `aic start -foreground`.

### Docker

```bash
# Build image locally (or pull a released tag when published)
make docker-build
docker run -d --name aic-pod --restart unless-stopped \
  -e KEY="<your KEY>" \
  -e HOST="https://ivec-ai.com" \
  -e WORK_DIR=/workspace \
  -v /host/workspace:/workspace \
  veypi/aic-pod:latest
```

## Configuration

CLI and Desktop share one state root (default `~/.aic`, overridable by absolute-path env var `AIC_STATE_DIR` to isolate multiple instances):

- `global_config.yaml`: machine-local settings (`commands`, `command_config`, etc.) and the current `host` pointer.
- `servers/<key>/config.yaml`: device credential `key` and `exec/fs/net/ssh` authorization settings for that server address. Scheme, non-default port and path prefix participate in `<key>`, preventing cross-platform credential/policy reuse.
- Legacy single-file `~/.aic/config.yaml` is only migrated on startup; saves write the layered files above.

Precedence: **explicit flag > environment variable > current server layer > global layer > struct defaults**. Reads tolerate unknown fields and fall back on invalid values, and never rewrite files. Writes use atomic saves under `cfg.LockUpdate`.

Common environment variables / flags / config keys (flag names follow field `json` tags):

| Environment | CLI flag | Default | Description |
|---|---|---|---|
| `KEY` | `-key` | empty | Device credential `<host_id>.<4-segment credential>` (CLI/Docker binding; Desktop login uses Ensure/Issue) |
| `HOST` | `-host` | `https://ivec-ai.com` | Platform base URL (path prefix supported; WSS NATS endpoint derived from it) |
| `WORK_DIR` | `-work_dir` | system temp dir | Execution working directory (`~` expanded, saved absolute) |
| `EXEC_TIMEOUT` | `-exec_timeout` | `30m` | Background execution wall-clock timeout |
| `HOME_PATH` | `-home_path` | `/` | Default Desktop workspace path (must start with `/`) |
| `RTC` | `-rtc` | `true` | Answer WebRTC direct links from owner pages |
| `EXEC_POLICY` | `-exec_policy` | `open` | Default command admission stance: `open` / `deny` |
| `FS_POLICY` | `-fs_policy` | `deny` | Default FS write stance (`deny` = only rules/builtin roots writable, reads open except denies; or `open`) |
| `FS_RULES` | `-fs_rules` | empty | Ordered FS rules (`deny:...` / `ro:...` / `rw:...`; evaluated by `level + original order`) |
| `NET_POLICY` | `-net_policy` | `open` | Outbound stance: `open` / `deny` (see sandbox doc for builtin `localhost:*` handling) |
| `NET_RULES` | `-net_rules` | empty | Ordered NET rules (`allow:` / `deny:` + `host[:port]`) |
| `NET_UPSTREAM_PROXY` | `-net_upstream_proxy` | empty | Explicit upstream for darwin `net_policy=deny` egress proxy (never from ambient proxy env) |
| `SSH_POLICY` | `-ssh_policy` | `deny` | Pod `ssh/scp/sftp` target stance (does not constrain `/bin/ssh`) |
| `SSH_RULES` | `-ssh_rules` | empty | Ordered SSH target rules (`allow:` / `deny:` + `host[:port]`) |
| `NO_SANDBOX` | `-no_sandbox` | `false` | Owner machine-level sandbox bypass switch (use with care; per-request `nosandbox` still requires approval) |

Settings entry points: `aic config get|set`, `aic bind|unbind` (JSON or credential over stdin/stdout), or the Desktop native settings window. Runtime/permission edits take effect after restarting the execution layer (`commands` entries support hot reload). **See [host-sandbox.md](docs/reference/host-sandbox.md) for rule syntax and level semantics — do not guess priority from list position alone.**

## CLI and terminal TUI

```bash
aic                                  # interactive TTY = inline Agent TUI; non-interactive = start
aic agent [-agent <id>]              # explicitly start the terminal Agent TUI
aic start [-foreground]              # start execution layer (managed via systemd/launchd; foreground needs -foreground)
aic stop                             # stop execution layer (verifies state.json pid/executable identity)
aic restart [-foreground]            # restart execution layer
aic status                           # show version/manager/connection status (never prints key)
aic config get | config set          # read/write local settings (JSON via stdin/stdout)
aic bind | unbind                    # bind / unbind device credential (credential via stdin)
aic version                          # print client version
aic -host <url> -key <key> ...       # one-off flag overrides (not saved to config)
```

The inline TUI uses Bubble Tea v2 (no AltScreen; completed messages stay in native terminal scrollback): `Enter` sends, `Shift+Enter` / `Ctrl+J` / `Alt+Enter` newline; slash commands include `/new`, `/agents`, `/sessions`, `/model`, `/help`, `/quit` (or `/exit`). `Ctrl-C` stops the running turn or exits when idle. Non-TTY stdin/stdout uses plain text output and exits after EOF and queue drain. The TUI never executes local commands or forwards commands to a local Pod.

## Security model summary

- `exec_policy` gates calling a command instance. `grant_approved` (the trusted per-message human-approval flag in the signed envelope) allows only `grant` rule mutations and explicitly requested `nosandbox` in this script — approval alone does not change rules.
- `ssh_policy` applies only to Pod's virtual `ssh/scp/sftp` commands (and `git`'s managed SSH transport); `/bin/ssh` is a physical command governed by `exec_policy` + vbox `fs_policy/net_policy`. Similarly, the virtual `git` command separates managed SSH transport (`gitx`) from the vbox-sandboxed trusted-git path for non-managed arguments.
- Full rules, level priority and hard-protection paths: [docs/reference/host-sandbox.md](docs/reference/host-sandbox.md).

## Build and development

Dependencies: Go 1.27 (`go.mod`); Node 22+ for Desktop resource download scripts and `mobile/host-runtime` tests/builds; `go-winres` for Windows CLI resources; ESP-IDF v5.5.x for ESP32 firmware.

```bash
go build -o aic ./cmd/aic        # build binary for current OS
go build ./... && go vet ./... && go test ./...

make                            # CLI for current OS → dist/aic-cli-<os>-<arch>
make cli-all                    # 5 CLI targets (linux/darwin amd64+arm64, windows amd64)
make mygo-darwin-arm64          # Desktop macOS → .app + DMG (ad-hoc, unnotarized locally)
make mygo-windows-amd64         # Desktop Windows GUI single exe
make mygo-linux-amd64           # Desktop Linux tar.gz / deb / rpm
make docker-build               # CLI + Docker image
```

> **Verify without workspace masking**: `go.work` resolves sibling checkouts locally. Before release, verify with `GOWORK=off go build ./...`, `GOWORK=off go test ./...` and `GOWORK=off make mygo-resources-<target>` so `go.mod` pins are proven sufficient.

Release flow: green `dev` → merge and push `main` → create and push a single annotated `v*` tag on `main` to trigger CI (3 desktop + 5 CLI targets + GitHub Release) → switch back to `dev`. **Do not pre-create the same GitHub Release locally with `make release`** — the CI Release job fails if a release with that tag already exists. Full steps, signing/notarization and mobile store checklists are in [docs/guides/release.md](docs/guides/release.md).

## Documentation

- Documentation map: [docs/index.md](docs/index.md) (normative docs are in Chinese)
- Architecture: [docs/architecture/overview.md](docs/architecture/overview.md) and [docs/architecture/interaction-exec.md](docs/architecture/interaction-exec.md)
- Host exec/fs & tool protocols: [docs/reference/hosts-tools.md](docs/reference/hosts-tools.md); MCP registration & flags: [docs/reference/host-vtools.md](docs/reference/host-vtools.md)
- Permissions & sandbox: [docs/reference/host-sandbox.md](docs/reference/host-sandbox.md)
- Workspace bridge `window.aicHost`: [docs/reference/client-bridge.md](docs/reference/client-bridge.md)
- Mobile shell & JS Host: [docs/reference/mobile.md](docs/reference/mobile.md), [docs/reference/mobile-host.md](docs/reference/mobile-host.md)
- Bluetooth Nearby provisioning: [docs/reference/nearby.md](docs/reference/nearby.md); Managed SSH / git: [docs/guides/managed-ssh.md](docs/guides/managed-ssh.md), [docs/guides/managed-git.md](docs/guides/managed-git.md)
- Subproject build READMEs: [`mobile/README.md`](mobile/README.md), [`mobile/host-runtime/README.md`](mobile/host-runtime/README.md), [`esp/README.md`](esp/README.md)
- Changelog & roadmap: [CHANGELOG.md](CHANGELOG.md), [docs/development/todo.md](docs/development/todo.md)

## License

MIT ([LICENSE](LICENSE)).
