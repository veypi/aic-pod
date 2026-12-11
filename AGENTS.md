# Repository Guidelines

Notes for AI agents and contributors working **in this repository**. The user-facing overview
is [README.md](README.md) (Chinese) / [README.en.md](README.en.md) (English).

## What this repo is, and what it is not

The **device-side client** of the AIC platform: it connects out over NATS WebSocket / WebRTC and
exposes the host's capabilities (exec, fs, ssh/scp) plus skill-package services (browser, cua,
blender) as tools an LLM can call.

This repo owns: configuration and grant lifetimes, execution scheduling, command registration
and command implementations, the exec/fs tool layer, transport contracts, desktop packaging and
the CLI. It is the integration point for vsh (virtual shell and uniform `exec_policy` admission)
and vbox (native-process FS/NET sandboxing); those libraries do not own each other's concerns.
It does **not** own: the platform side (accounts, approvals, prompts), or skills — skills are static
cloud content, and device-side skills arrive as ordinary packages (root `manifest.json` + `src/`),
registered as vsh root commands: browser/cua are preinstalled at startup from embedded content
(`exec/host/command_preinstall.go`) with prebuilt binaries shipped in releases; other packages
are installed with `commands install <id>`. The in-repo skill runner/registry mechanism
(`libs/skillrun`, `libs/uiscript`, `protocol/hosts_tools`) was removed on purpose; do not
reintroduce it. Pod ships no package-specific code: preinstall is content distribution only,
and the shared manifest parser lives in `aic-skills/manifest`.

## Layout

- `core/` — shared kernel: `cfg` (one config file) and `protocol` (wire contracts); `creds` owns
  the device credential.
- `exec/` — the optional execution layer (device host, execution engine, fsx/hostfs, indexer, rtc,
  mcpx/vtools, gitx/sshx, imageutil, walkrules); `exec/pod` assembles the host session.
- `cmd/aic/` — the single binary `aic` (`go build ./cmd/aic`): the `config` / `bind` / `unbind`
  settings surface, the execution-layer lifecycle commands (`start` / `stop` / `restart` / `status` / `gui`,
  `cmd/aic/lifecycle.go`), and the terminal interaction layer entry (`agent`, `cmd/aic/agent.go`).
- `interact/` — the CLI interaction layer kernel (session client + SSE + REPL). Orthogonal to the
  execution layer: it only uses `core/cfg` / `core/protocol`, never `exec/host` or `exec/execution`; no local
  execution, no command forwarding, no execution-layer status in the REPL.
- `desktop/` — Electron shell with the Go backend as a child process, plus the settings UI and
  packaging (`electron-builder.yml`, `cua.json`). `node_modules/` and
  `vendor/` are build artifacts: do not scan, link or "fix" them.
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
- `Makefile`, `Dockerfile`, `resources/` (icons + `winres.json`), `desktop/scripts/` (packaging hooks), `dist/` (build output).

## Build & test

```sh
go build ./... && go vet ./... && go test ./...
go build ./cmd/aic ; go run ./cmd/aic

make             # cli for the current platform → dist/aic-cli-<os>-<arch>
make cli-all     # cli for every platform
make backend-bin ; make desktop-deps ; make desktop-darwin-arm64 ; make desktop-windows-amd64
make docker-build ; make docker-push ; make release ; make clean ; make help
```

- Go 1.27 (see `go.mod`). The desktop build needs Node 22+; Windows CLI resources need `go-winres`
  (`cmd/aic/rsrc_windows_amd64.syso`); the Windows desktop build needs `mingw-w64`
  (`brew install mingw-w64`).
- Sandbox behavior needs real backends: Seatbelt on macOS, bubblewrap + usable user namespaces on
  Linux, a real token/handles on Windows. Cross-compiling is not verification — write "not
  verified" instead of "passes".
- SSH integration cases need `nosandbox`: the sandbox blocks the loopback listener they rely on.
- **Fixture names must avoid the built-in credential deny patterns** (`*.pem`, `.env`, `id_rsa*`,
  `.ssh/**`, …). The exec sandbox denies writes to those paths, so such a case fails with EPERM and
  looks like a product bug. This bites whenever a test writes a `.env`-style temp file.
- Desktop shell tests: `node --test desktop/*.test.cjs` (`host-state`, `backend-startup`).

## Invariants (do not break without an explicit decision)

- **Sandbox fails closed**: with no usable backend the command is not run — never run bare.
- **`nosandbox` is request-level and separately approved**: it always escalates to Critical(4) and
  an approval does not by itself waive the sandbox.
- **Uniform command admission (current)**: every registered command — builtins, Pod
  commands, MCP commands and vbox-backed native-program commands — passes through the same
  `exec_policy` gate in vsh before its implementation runs. No SSH-only, native-only or
  management-command bypass channel. Rejection means the implementation is not called.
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
- **No local listening port**: the settings surface is the shared config file plus
  `aic config`/`aic bind` (the desktop window spawns the same subcommands over Electron IPC). Do
  not reintroduce a local management API.
- **Lifecycle semantics**: bare `aic` = Agent REPL on an interactive TTY, `start` otherwise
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
- **Version source of truth is `git describe`**, injected into `cfg.Version` at build time (the
  fallback default lives in `core/cfg/config.go`, with a `v` prefix). `desktop/package.json` is a second
  stored copy — electron-builder takes the product version from it — synced only by `make
  desktop-version` (the desktop make targets run it; packaging that bypasses make ships a stale
  version). Pushing a `v*` tag triggers the release workflow.
- **Skills are ordinary packages**: pod embeds no skill code and ships no package-specific
  branches. browser/cua/blender live in `aic-skills` as packages with their own services (browser
  drives Chrome over CDP; cua launches the official `cua-driver mcp`; blender runs the
  off-the-shelf `blender-mcp` service). The Pod only registers, starts and streams them: package commands are
  vsh root commands, package streams are `<alias>:<stream>` RTC labels. The desktop build still
  ships the runtime binaries (`desktop/*.json`) and injects their **executable paths**
  (`AIC_BROWSER_PATH` for the bundled Chrome — the package only accepts a file path, never a
  directory; `desktop/runtime-paths.cjs` is the single source of the per-platform file names).
  The browser package otherwise falls back to `AGENT_BROWSER_EXECUTABLE_PATH` and the owner's
  `~/.aic/browser/config.env`.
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
  and note anything that requires a device restart (e.g. backend-only changes need the desktop shell
  rebuilt via `make backend-bin`).

## Commits & releases

Short imperative subjects scoped to one change. To release: bump `core/cfg/config.go`'s `Version`, add
the CHANGELOG section, then push a `v*` tag — CI builds the desktop and CLI for every platform and
creates the GitHub Release.
