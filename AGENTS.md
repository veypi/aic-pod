# Repository Guidelines

Notes for AI agents and contributors working **in this repository**. The user-facing overview
is [README.md](README.md) (Chinese) / [README.en.md](README.en.md) (English).

## What this repo is, and what it is not

The **device-side client** of the AIC platform: it connects out over NATS WebSocket / WebRTC and
exposes the host's capabilities (exec, fs, ssh/scp) plus skill-package services (browser, cua,
blender) as tools an LLM can call.

This repo owns: configuration and grant lifetimes, execution scheduling, command registration
and command implementations, the exec/fs tool layer, transport contracts, desktop packaging and
the CLI. It is the integration point for vsh (virtual shell and command scheduling) and vbox
(native-process FS/NET sandboxing); Pod owns command admission, and those libraries do not own
each other's concerns.
It does **not** own: the platform side (accounts, approvals, prompts), or skills — skills are static
cloud content, and device-side skills arrive as ordinary packages (root `manifest.json` + `src/`),
registered as vsh root commands: browser/cua are preinstalled at startup from embedded content
(`exec/host/command_preinstall.go`) with prebuilt binaries shipped in releases; other packages
are installed with `commands install <id>`. The in-repo skill runner/registry mechanism
(`libs/skillrun`, `libs/uiscript`, `protocol/hosts_tools`) was removed on purpose; do not
reintroduce it. Pod ships no package-specific code: preinstall is content distribution only,
and the shared manifest parser lives in `aic-skills/manifest`.

## Layout

- `core/` — shared kernel: layered `cfg` (global + per-server files), `protocol` (wire
  contracts), `creds` (device credential), and `cuares` (generated desktop CUA resources).
- `exec/` — the optional execution layer (device host, execution engine, fsx/hostfs, rtc,
  mcpx/vtools, gitx/sshx, imageutil, walkrules); `exec/pod` assembles the host session.
- `cmd/aic/` — the single binary `aic` (`go build ./cmd/aic`): the `config` / `bind` / `unbind`
  settings surface, the execution-layer lifecycle commands (`start` / `stop` / `restart` / `status`,
  `cmd/aic/lifecycle.go`), and the terminal interaction layer entry (`agent`, `cmd/aic/agent.go`).
- `interact/` — the CLI interaction layer kernel (session client + SSE + Bubble Tea v2 inline TUI;
  `tui*.go` model/input/view, `render.go` glamour Markdown, `repl.go` entry). Orthogonal to the
  execution layer: it only uses `core/cfg` / `core/protocol`, never `exec/host` or `exec/execution`; no local
  execution, no command forwarding, no execution-layer status in the TUI. Non-TTY stdin uses line input and
  non-TTY stdout disables live frame rendering (plain blocks only); non-TTY slash lists stay text lists.
- `gui/` — MyGo native login/settings/tray windows plus the platform WebView; GUI and execution
  layer share one process. `build/` holds MyGo entitlements, public CA certificates and the
  fixed-version CUA downloader; generated binaries stay out of Git.
- `docs/` — Chinese design and operational docs, unified layout (shared across the ivec
  repos): `index.md` is the map; `architecture/overview.md` (current architecture),
  `reference/` (`host-sandbox.md` = security/authorization contract, `hosts-tools.md` =
  tool and MCP surface + execution boundary, `host-vtools.md` = service registration),
  `guides/` (`browser.md`, `managed-ssh.md`, `managed-git.md`, `release.md`),
  `development/` (`todo.md`, `baselines/`; landed design notes are not kept in the repo).
  Root holds only READMEs, `CHANGELOG.md` and
  this file; completed changes go to the changelog, future plans only to
  `docs/development/todo.md`. Move a document ⇒ update every `docs/...` pointer in code
  comments in the same turn.
- `Makefile`, `Dockerfile`, `resources/` (generated platform resources + `winres.json`),
  `build/scripts/` (resource sync), `dist/` (build output).

## Build & test

```sh
go build ./... && go vet ./... && go test ./...
go build ./cmd/aic ; go run ./cmd/aic

make             # cli for the current platform → dist/aic-cli-<os>-<arch>
make cli-all     # cli for every platform
make mygo-darwin-arm64 ; make mygo-windows-amd64 ; make mygo-linux-amd64
make docker-build ; make docker-push ; make release ; make clean ; make help
```

- Go 1.27 (see `go.mod`). Desktop resource sync needs Node 22+; Windows CLI resources need
  `go-winres`. CLI and Windows/Linux Desktop build without cgo; only Darwin Desktop enables
  CGO for CoreBluetooth Nearby (`aic_desktop` + `tinygo.org/x/bluetooth`). No Electron.
- Sandbox behavior needs real backends: Seatbelt on macOS, bubblewrap + usable user namespaces on
  Linux, a real token/handles on Windows. Cross-compiling is not verification — write "not
  verified" instead of "passes".
- SSH integration cases need `nosandbox`: the sandbox blocks the loopback listener they rely on.
- **Fixture names must avoid the built-in credential deny patterns** (`*.pem`, `.env`, `id_rsa*`,
  `.ssh/**`, …). The exec sandbox denies writes to those paths, so such a case fails with EPERM and
  looks like a product bug. This bites whenever a test writes a `.env`-style temp file.
- Desktop UI tests: `go test ./gui`; embedded resources: run the matching
  `make mygo-resources-<os>-<arch>` target, then `go test -tags=aic_desktop ./core/cuares ./exec/host ./gui`.

## Invariants (do not break without an explicit decision)

- **Sandbox fails closed**: with no usable backend the command is not run — never run bare.
- **`nosandbox` is request-level and separately approved**: it always escalates to Critical(4) and
  an approval does not by itself waive the sandbox.
- **Uniform command admission (current)**: Pod owns admission, not vsh. Registered commands
  (Pod, MCP and other registry commands) pass through `guardedRegistry`; native programs resolved
  through the file-command path are admitted by `resolveFileCommand`. Both use the same exec rules,
  with no SSH-only, native-only or management-command bypass. Rejection means the implementation is
  not called and no native process starts. Shell-language builtins are not external capabilities and
  do not take this gate.
- **Policies belong to command implementations**: vbox-backed commands encapsulate FS/NET and
  call vbox; Pod `ssh` uses `ssh_policy`; Pod `curl` uses `net_policy`. Native-program commands
  are ordinary registered commands from vsh's perspective. `ssh_policy` never constrains
  `/bin/ssh`, and `/usr/bin/git` is never intercepted by `gitx`.
- **Configuration and grants**: Pod owns fs/net/ssh/exec configuration, session grants and
  permanent grants. Target FS/NET matching is `level + original order`; AI/session/permanent
  grants are level 0, built-in hard protection is level 1, and direct owner configuration may
  explicitly use higher levels. `Class` never derives level. Built-in writable roots are workspace
  / session dir / system temp. Changing the decision formula means updating
  `docs/reference/host-sandbox.md` in the same turn.
- **No execution-layer rule patches**: `tool:` / `ToolOnly` are removed. Syntax errors and
  unsupported platform capabilities are distinct; an unsupported vbox policy rejects only the
  dependent native command before launch and never disables unrelated commands, drops rules or
  reroutes to another command implementation.
- **No local listening port**: the settings surface is the layered config files plus native
  MyGo settings and `aic config`/`aic bind`. Do not reintroduce a local management API.
- **Lifecycle semantics**: bare `aic` = inline Agent TUI on an interactive TTY, `start` otherwise
  (never foreground-blocking). Foreground requires explicit `aic start -foreground`; there is
  no daemonize path. Service units (systemd / launchd plist) and the Docker ENTRYPOINT must use that
  explicit form. `start` refuses to run when another execution-layer instance is alive
  (state.json pid + exe verification), and `stop` never signals an unverified pid.
- **Config semantics**: precedence flag > env > config file > struct default; tolerant parse (unknown
  fields ignored, bad field falls back to its default); reads never rewrite the file; writes only
  when saving; a broken file still starts on defaults.
- **Protocol contracts are transport-independent and versioned** (`hosts_nats/3`, `hosts_rtc/3`):
  wire changes bump the version, and `core/protocol/tool` `Request{protocol, request_id, action,
  exec|cancel_id|fs}` stays the single action face — exec carries the whole script only, native fs
  goes through the same face.
- **Version source of truth is `git describe`**, injected into `cfg.Version` for CLI builds and
  passed as `mygo build -version` for desktop builds. The fallback lives in `core/cfg/config.go`;
  `mygo.json` is only a development fallback. Pushing a `v*` tag triggers the release workflow.
- **Skills are ordinary packages**: pod embeds no skill code and ships no package-specific
  branches. browser/cua/blender live in `aic-skills` as packages with their own services (browser
  drives Chrome over CDP; cua launches the official `cua-driver mcp`; blender runs the
  off-the-shelf `blender-mcp` service). The Pod only registers, starts and streams them: package commands are
  vsh root commands, package streams are `<alias>:<stream>` RTC labels. Desktop builds embed
  CUA launchers and the pinned cua-driver via `core/cuares`; the build regenerates them from
  `build/cua.json` (version + SHA-256). Browser keeps its package-owned Chrome discovery and
  `AIC_BROWSER_PATH` / `AGENT_BROWSER_EXECUTABLE_PATH` fallbacks.
- **MCP services are lazily started and shared**, and a service with `idle_timeout` is released
  after that much idleness (in-flight requests count as activity; a call renews it) — release is a
  control action and must not log as a failure. Skill packages declare their own `idle_timeout`
  in the root manifest (browser/cua/blender: 30m); owner MCP entries registered through
  `commands add` keep their configured value.
- `exec/hostfs` echoes caller-facing paths and stable error kinds (`not_found`,
  `permission_denied`, `filesystem_error`) — keep errors actionable rather than collapsing
  everything into `internal`.

## Docs & language

- `README.md` is **Chinese** and is the repo's main, human-facing entry point; `README.en.md` is
  the English mirror. Both open with a language switcher line and must be updated together. Keep
  editorial detail (repo map, verification workflow, invariants) in this file instead of the
  READMEs.
- `docs/*.md` stay Chinese: they are the normative design/security docs, and the READMEs link to
  them directly.
- `CHANGELOG.md`: one section per version (`## 未发布` while unreleased), breaking changes first,
  and note anything that requires a device restart or a desktop rebuild.

## Commits & releases

Short imperative subjects scoped to one change. To release: bump `core/cfg/config.go`'s `Version`, add
the CHANGELOG section, then push a `v*` tag — CI builds the desktop and CLI for every platform and
creates the GitHub Release.

## Branching & Release

- `main` is the trunk (stable line); `dev` is the development branch. Day-to-day work happens on `dev`;
  `main` takes no direct commits.
- Release flow:
  1. Get the build and tests green on `dev` (`go build ./... && go test ./...`)
  2. Update the CHANGELOG version section and any affected docs
  3. Commit and push `dev`
  4. Merge `dev` into `main`
  5. Tag the release on `main` and publish it
  6. Switch back to `dev`
- Never force-push or delete `main` / `dev`; a published tag is never rewritten.
