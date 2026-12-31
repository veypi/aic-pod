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

- `core/` — shared kernel: layered `cfg` (global + per-server files, `AIC_STATE_DIR`),
  `protocol` (wire contracts and CONNECT protocol version), `creds` (device credential
  Ensure/Issue lifecycle), `nearby` (`aic_nearby/1` outer channel, framing, BLE transport and
  direct configuration), and `cuares` (generated desktop preinstalled resources).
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
  layer share one process. Owns `window.aicHost` and `window.aicDesktop` injection. `build/` holds
  MyGo entitlements, public CA certificates and the fixed-version CUA downloader; generated
  binaries stay out of Git.
- `mobile/` — native shells (`ios/`, `harmonyos/`, `android/`) and shared `host-runtime/` (the
  single-file inline JS Host bundle for iOS/HarmonyOS hidden WebViews). After changing
  `host-runtime/src/` run `npm run build` there and rebuild the App; JS unit tests use `npm test`.
- `esp/` — standalone ESP-IDF C11 edge client and SmartRing reference firmware (pure C/CMake,
  ignored by root `go test ./...`). Host C tests + ASan/UBSan run via `esp/tests/run_host_tests.sh`.
- `client-bridge/` — shared native-shell strings (`l10n.json`, the single copy source for shells)
  and OPAQUE / provider-icon packaging helpers. Not a Go package.
- `docs/` — Chinese design and operational docs, unified layout (shared across the ivec
  repos): `index.md` is the map; `architecture/overview.md` (current architecture),
  `reference/` (`host-sandbox.md` = security/authorization, `hosts-tools.md` = tool/exec
  wire contract, `host-vtools.md` = MCP parameter/registration surface, `client-bridge.md` =
  workspace `window.aicHost` bridge, `mobile.md` = mobile native shell product contract,
  `mobile-host.md` = mobile JS Host runtime, `nearby.md` = Nearby direct provisioning,
  `brand-assets.md` = brand/icon spec), `guides/` (`browser.md` = Browser/CUA/Blender packages
  and embedded CUA runtime, `managed-ssh.md`, `managed-git.md`, `release.md` = build/release,
  macOS and mobile signing/filing/store submission), `development/` (`todo.md` only; landed
  design notes and completed implementation plans are not kept in the repo).
  Root documentation holds only READMEs, `CHANGELOG.md` and this file (standard open-source
  files such as `LICENSE` excepted); subproject READMEs cover build/test/local layout only.
  Completed changes go to `CHANGELOG.md`, future plans only to `docs/development/todo.md`.
  Move or rename a document ⇒ update every `docs/...` pointer in code comments, Markdown links,
  subproject READMEs and `docs/index.md` in the same turn (never rewrite historical CHANGELOG entries).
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
  `GOWORK=off make mygo-resources-<os>-<arch>` target, then `GOWORK=off go test -tags=aic_desktop ./core/cuares ./exec/host ./gui`.
  Release verification MUST pass with `GOWORK=off` and `GOWORK=off go mod tidy -diff` (workspace builds hide stale `go.mod` pins).
- Mobile JS Host runtime: `cd mobile/host-runtime && npm ci --no-audit --no-fund && npm test && npm run build`.
  ESP C core host tests (with ASan/UBSan): `bash esp/tests/run_host_tests.sh`. Android Gradle build requires a
  configured Android SDK — state "not verified" when SDK/Gradle is unavailable.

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
- **Protocol naming contract (keep three labels distinct; normative source
  `docs/reference/hosts-tools.md`)**: (1) `ConnectProtocolVersion` is the full version label
  (current `"aic/1"`, future e.g. `"aic/1.1"`) = server minimum required version; numeric
  `ProtocolVersionAtLeast(client, min)` / `CompareProtocolVersion` take full `"aic/x.y"` labels,
  validate the `aic/` prefix and compare dot-separated numeric parts (`aic/1 < aic/1.1`,
  `aic/1.10 > aic/1.2`); bare numbers without `aic/` are invalid. Clients declare CONNECT
  `name = "<ConnectProtocolVersion>/<instance>"` (`ConnectClientName` → currently `"aic/1/<instance>"`);
  `ParseConnectProtocolVersion` returns the full label. Platform `natsauth` enforces `client >= min`
  before DB lookup; `client_version` is display-only (`MinPodVersion` is removed).
  (2) `ToolProtocol` (derived `var` = `"aic/" + major`, JS `TOOL_PROTOCOL`, C `AIC_PROTOCOL_NAME`,
  current `"aic/1"`) is the NATS / HTTP `proxy` `Request/Response.protocol` value and NATS HMAC prefix
  (`ToolProtocol + "\n"`, current `"aic/1\n"`). Host ↔ host WebRTC tools use `RtcToolProtocol = "aic_rtc/1"`
  (`RtcRequest.Tool.protocol`) and DataChannel label `RtcChannel = "aic_rtc/1"` — distinct from `ToolProtocol`,
  and `caps.mgmt.transports.rtc.protocol` advertises `aic_rtc/1` while `proxy.protocol` is `aic/1`.
  Keeping `ToolProtocol` a family tag lets `>=` admit newer same-major NATS clients; wire subjects are
  uplink `u.{uid}.hup.{host_id}.caps|presence` and downlink `u.{uid}.hdn.{host_id}.tools.req` (exact
  subscription, queue group `host_id`), with `cancel` as a request `action` (`exec`/`fs`/`cancel` only).
  (3) `NearbyProtocol = "aic_nearby/1"` is ONLY the outer BLE provisioning frame `protocol`
  (`hello`/`apply`/`relay`); inner relayed `nats_request` and nested outer `response` tool
  envelopes use `ToolProtocol`.
- **Upgrade discovery & retry behavior (broker masks auth errors as `Authorization Violation`)**:
  public unauthenticated `GET /api/link/protocol` (`Cache-Control: no-store`) returns
  `{"min_protocol_version":"aic/1"}` (full label). Clients only treat failure as version-too-old
  when min label passes `IsProtocolVersionLabel` and local version is numerically `<` min (or an
  explicit `protocol_upgrade_required` marker is present). Go Pod sets in-memory `protocolBlocked`
  (stops reconnect until process restart) and writes `state.json` `last_error`; mobile JS Host sets
  `upgrade_required: true` and stops retries until a fresh `start()` resets it (status payload
  exposes `upgrade_required`, `credential_invalid` stays false — native iOS/Harmony shells store/
  forward status but do NOT yet pop a dedicated `upgrade_required` native modal); ESP32 enters
  `AIC_CLIENT_UPGRADE_REQUIRED` and sleeps 60s in a low-frequency re-probe loop.
- **Version source of truth is `git describe`**, injected into `cfg.Version` for CLI builds and
  passed as `mygo build -version` for desktop builds. Development fallbacks are `core/cfg/config.go`
  `Version` (with `v`) and `mygo.json` `version` (without `v`), kept aligned with the CHANGELOG
  section at release time. Pushing a single `v*` tag triggers `build.yml` (3 desktop + 5 CLI targets
  and GitHub Release). Never pre-create the GitHub Release locally with `make release` before CI
  runs — the CI release job aborts if a Release for that tag already exists.
- **Device credentials (native vbase JWT only, `/api/link` only)**: NATS CONNECT `auth_token` is a
  native vbase JWT (`type=static` key JWT or `type=access` user JWT), never a self-minted envelope.
  Mobile (iOS/Harmony) and ESP32 use `/api/link/ensure` + `/api/link/issue` to obtain a fixed `host_id`
  `type=static` key: composite `<host_id>.<4-segment>` stays local (segment 4 = HMAC secret), JWT first
  three segments go on wire as `auth_token` and tools envelopes use K_tool HMAC (`UseHMAC=true`).
  Desktop login sessions use `EnsureHostOnly` + native access JWT directly (`UseHMAC=false`, no HMAC).
  `exec_lang` dialects are `vsh` (default) / `js` (mobile QuickJS) / `webjs` (browser JS) / `cmd` (ESP32
  single command line, no pipes); `caps.ui_bridge: true` marks hosts supporting unified `tabs`/`ui`
  (and `fs.actions: []` means no `fs`, never advertise `fs` for it).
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
  the English mirror. Both carry the language switcher line near the top and must be updated
  together with matching sections. Keep
  editorial detail (repo map, verification workflow, invariants) in this file instead of the
  READMEs.
- `docs/*.md` stay Chinese: they are the normative design/security docs, and the READMEs link to
  them directly.
- `CHANGELOG.md`: one section per version (`## 未发布` while unreleased), breaking changes first,
  and note anything that requires a device restart or a desktop rebuild.

## Commits & releases

Short imperative subjects scoped to one change. Release prep: align `core/cfg/config.go`'s `Version`
(`vX.Y.Z`), `mygo.json`'s `version` (`X.Y.Z`) and the `CHANGELOG.md` version section (breaking items
first), update `go.mod` pins only after upstream tags exist on GitHub, run `GOWORK=off go mod tidy`
and verify `GOWORK=off` build/vet/test (CI checks `go mod tidy -diff` and builds tag resources with
`GOWORK=off` semantics).

## Branching & Release

- `main` is the trunk (stable line); `dev` is the development branch. Day-to-day work happens on `dev`;
  `main` takes no direct commits.
- Release flow:
  1. Get the build and tests green on `dev`, and verify `GOWORK=off` independence + `go mod tidy -diff`.
  2. Align `core/cfg/config.go` `Version`, `mygo.json` `version` and the `CHANGELOG.md` version section; update affected docs.
  3. Commit and push `dev` (`git push origin dev:refs/heads/dev`).
  4. Merge `dev` into `main` and push `main` (`git push origin main:refs/heads/main`).
  5. Create an annotated `vX.Y.Z` tag on `main` and push only that tag (`git push origin refs/tags/vX.Y.Z:refs/tags/vX.Y.Z`). Never run local `make release` to pre-create the GitHub Release.
  6. Switch back to `dev` (`git switch dev`).
- Never force-push or delete `main` / `dev`; a published tag is never rewritten.
