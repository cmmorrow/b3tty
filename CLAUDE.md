# CLAUDE.md

Guidance for Claude Code when working in this repository.

b3tty is a browser-based terminal emulator: a Go HTTP server bridges a pty to the browser over WebSockets, and xterm.js renders it. Each tab's shell runs in a session: a quick one in the server, a persistent one in a separate session-host process. The Go side is a Cobra CLI (`cmd/`) plus the server (`src/`); the client is TypeScript bundled by bun (`src/client/`).

## Commands

```bash
make setup          # bun install in src/client (first time)
make client         # bundle src/client → src/dist (gitignored); prerequisite of build/test/test-race
make build          # client + ./b3tty binary (version from VERSION)
make test           # Go tests (./...) + bun tests
make test-race      # Go tests with -race (separate CI job, not part of `make test`)
make format         # prettier, in place (format-check for CI)
make lint           # tsc --noEmit on client TS (there is no Go lint target)
make design-system  # component bundle for the design-system artifact → build/design-system
go test -v ./src -run TestName   # single Go test (./src/session for session tests)
```

`src/dist` must exist before Go compiles — the `//go:embed dist` directive requires it — so run `make client` before `go test` on a fresh checkout.

## Layout

- `main.go` → `cmd.Execute()`
- `cmd/` — CLI: `root.go` (config loading, shared state), `start.go` (server), `profile.go`, `settings.go` (also `requestRunningServer`, how CLI commands reach a running server), `theme.go`, `session.go` (`session list`/`kill`), `session_host.go` (hidden `session-host`, kept separate). Only `settings_test.go` and `session_test.go` have tests.
- `src/` — server (package `src`), one concern per file:
  - `serve.go` — `TerminalServer`, `Serve`, `newMux`, `apiRoutes`, CSP headers, embeds
  - handlers: `display_handler.go` (`/`, `/background`, auth helpers), `terminal_handler.go` (`/ws`), `session_handler.go` (`/sessions` API, sessions broadcast), `theme_handler.go`, `theme_manage_handler.go` (import/copy/delete/reload), `profile_handler.go`, `settings_handler.go` (and WebSocket broadcasts), `setup_handler.go` (first-run page)
  - themes: `theme_catalog.go` (lookup across sources, `LoadThemeState`), `theme_package.go` (`.b3theme` export/import), `plugin_store.go` (installed packages on disk), `theme_ops.go` (operations shared by the handlers and the CLI)
  - `config.go` (typed config + all config-writing functions, `SessionRegistryDir`), `models.go` (data types), `defaults.go` (constants), `utils.go`, `lock.go`, `asset_compression.go`
  - `templates/` (`terminal.tmpl`, `setup.tmpl`), `default_themes/*.json` (the two built-in themes, b3tty-dark and b3tty-light, which the setup page offers), `assets/` (hand-authored static files, committed), `dist/` (bun output, gitignored)
- `src/session/` — package `session`, sessions minus their HTTP handlers: `session.go` (`Session` interface, `localSession`), `buffer.go` (replay buffer), `protocol.go` (host codec), `host.go` (host logic, socket placement), `host_linux.go`/`host_other.go` (platform bits of the host), `host_process.go` (`SpawnHost`, `RunHostProcess`), `remote.go` (`Remote`, the server's client of a host), `manager.go` (`Manager`), `registry.go` (registry files), `scan.go` (startup scan, kill-only sessions), `ops.go` (shared by the server and `b3tty session`), `json.go` (`JSON`, a session as the API shows it), `procargs_*.go` (reading another process's argv), `testhooks.go` (exported test support; see Sessions → Tests), `sessiontest/` (helpers for `src`'s tests)
- Leaf packages that `src` and `src/session` share, which import neither: `src/logger` (log helpers), `src/auth` (`GenerateToken`, `ValidToken`, `TOKEN_LENGTH`), `src/profile` (`Profile`). `session` must never import `src`: anything both need goes in a leaf package.
- `scripts/export-legacy-themes.sh` — exports the themes removed from the built-ins in 1.14.0 as `.b3theme` packages (built-ins can't be exported, so it re-adds them as user themes in a scratch HOME first)
- `src/client/` — `terminal.ts` (entry: xterm setup, WebSocket, event wiring), `connection-state.ts` (a tab's connection to its session), `api.ts` (all HTTP calls), `types.ts`, `validators.ts`, `design.ts` (design tokens and shared CSS), `command-search.ts`, `shade-swap.ts`, `components/` (web components), `design-system/` (design-system artifact build)

## Server

**Config.** Viper only *locates* the config file (`~/.config/b3tty/conf.yaml` or `/etc/b3tty/`). Values are read by `src.LoadConfig`, one typed `yaml.v3` decode with `KnownFields(true)`, so unknown keys and wrong types fail with a line number. Precedence (CLI flag > config file > default) works by pre-seeding the `Config` with flag values before decoding, since yaml.v3 leaves absent keys untouched; each setting then needs only a `!startCmd.Flags().Changed(...)` guard. `ConfigKeys` exists only to tell an explicit zero from an absent key. A decode error is a warning for most commands but fatal for `start`.

**Writing config.** Every writer in `config.go` goes through `loadConfigMap`/`writeConfigMap` (preserving other top-level keys) and holds `configFileMu` — which only guards within one process, not a CLI command racing the server. YAML keys are hyphenated (`working-directory`, `selection-background`) and must match the struct `yaml:` tags, or the next start rejects the file. Store structs directly rather than hand-built maps so new fields can't be dropped.

**Shared state.** `TerminalServer` is shared by every request goroutine. `StateMu` guards the fields handlers mutate (`Client`, `Theme`, `Profiles`, `Themes`, `InstalledThemes`, `AvailableThemes`, `DefaultTheme`, `ActiveTheme`, `ProfileName`); hold it only long enough to copy values out — never across template execution, JSON encoding, or file I/O. Fields set before `Serve()` and never changed (`Server`, `ConfigFile`, `Plugins`, `NoBrowser`, `ShowMenubar`, `Version`, …) need no lock. `Sessions` (the `session.Manager`) has its own mutex, held the same way: never across I/O to a host.

**Restart-only settings.** Server settings (port, no-auth, no-browser, show-menubar) are persisted by `POST /settings` and `b3tty settings set` but apply only on restart. Terminal settings (fonts, ligatures, translucent shades, rows/columns, auto-resize) are applied live and broadcast to open sessions. `default-session` (`quick|new|auto`; `persistent` is an undocumented alias of `new`, normalized at decode) is read by `/ws` only when a tab names no session, so a change affects only tabs opened afterwards and never converts an open session.

**Adding an API endpoint.** Add it to `apiRoutes()` in `serve.go`, not directly to `newMux`: that wraps it in `requireToken` and `TestNewMuxRequiresTokenOnEveryAPIRoute` covers it. Mutating handlers must also call `requireSameOrigin`. Add the client call to `api.ts` (via `apiFetch`) and the same export to `design-system/mock-api.ts`. Return validation failures as a 400 with a plain-text reason (`http.Error`); the client shows that text.

**WebSocket protocol (`/ws?cols=&rows=&token=[&session=[&reconnect=1&client=]|&mode=quick]`).** pty output → binary messages; keyboard input → text; resize → JSON `{type:"resize",cols,rows}`. Server → browser control messages are JSON. Broadcasts to every tab: `{type:"theme"|"settings"|"themes",…}` (`broadcastTheme`/`broadcastSettings`/`broadcastThemeLists`) and `{type:"sessions",sessions:[…]}` (`broadcastSessions`, run by the manager's `OnChange`; metadata only, never output or tokens). To one tab, about its own session, `{type:"session",state}`: `attached` (always followed by the replay as the next binary message, even when empty), `taken-over` (sent before its WebSocket closes; the tab must not reconnect), `exited` (with `code`, -1 for a signal), `disconnected` (the server lost the host; not sent during server shutdown, when dropping host connections is deliberate). Every write to a connection holds that `wsClient`'s mutex.

**Lock file.** `~/.config/b3tty/b3tty.lock` (port, pid, token, protocol; mode 0600) is how CLI commands find and authenticate to a running server (`requestRunningServer`; `postToRunningServer` for best-effort notifications after changing config). A lock file whose pid is gone is a crashed server's, and `b3tty session` treats it as no server; a live pid that doesn't answer is an error, since that server may still own the sessions.

## Sessions

**Kinds.** A *quick* session belongs to the tab whose `/ws` opened it: closing that WebSocket kills it, and it ends with the server, so it runs in the server process as a `localSession`, with no host and no registry file. A *persistent* one runs in a host and outlives tabs and the server, until its shell exits or it is killed; closing an attached tab only `Detach`es it, and a tab that was taken over neither detaches nor kills. A `/ws` without `session` follows `default-session` (`?mode=quick` forces quick; any other `mode` is a 400 before the upgrade): `quick`, `new` (a persistent session, created at the tab's size, falling back to quick if its host can't be spawned), or `auto`, which re-attaches to the most recently used detached session (`RestoreCandidates`, ordered by `Info.LastUsed`) and otherwise does what `new` does. `auto` attaches with `AttachDetached`, which checks and attaches under the session's attach lock, so it never takes a session over, even from a tab racing it. The last detach time lives in the host (`detached_at` in its hello reply, set on a detach message or when the attached connection closes), so it survives a server stop or crash; an older host omits it and its session counts as used at creation.

**Bridge.** `terminalHandler` is only a WebSocket ↔ `Session` bridge; it gets every session from `ts.Sessions` and never touches a pty. A new attach takes a session over: the displaced client's callback sends `taken-over` and closes its WebSocket. The exception is a tab retrying on its own (`reconnect=1`, set only when `isReconnect`): it gets `taken-over` itself if another tab has the session (`Manager.Reattach`), or the tab `auto` just restored would lose it again. It may replace its own dropped connection, which the server may not have noticed yet; `client` carries the `clientId` that connection got with `attached`.

**Host.** Each persistent session runs in `b3tty session-host` (hidden), the same binary re-executed, behind `~/.config/b3tty/sessions/<id>.sock` (or a private dir under `$XDG_RUNTIME_DIR`/`$TMPDIR` when that path exceeds `sun_path`). `session.SpawnHost` starts it with `setsid`, writes its spec as JSON on stdin (never argv or env, and never a token; only `--id <id>` goes in argv, so a recorded pid can be told from a reused one), and hands it an owner socket on fd 3. The host still has a quick mode, ending its session when that socket hits EOF, and the startup scan kills quick hosts; but the server doesn't spawn them: a quick session ends with the server anyway, so a host buys it nothing. The host path must stay light: `initConfig` skips it, and package-level init anywhere in `src` is paid by every host (asset compression is lazy for that reason). The host never writes registry files. If a persistent session's host can't be spawned, `Create` fails: in-process it couldn't outlive the server.

**Inside a session.** `localSession` (in a host, or in the server for a quick session) owns the pty and child, runs the profile's startup commands once at creation, and reads the pty continuously even with nothing attached, since an unread pty blocks the shell. A persistent session keeps recent output in a byte-capped `outputBuffer` whose front is trimmed only where its escape/UTF-8 parser is in ground state, so a replay never starts mid-sequence; a quick one keeps only what arrives before its first `Attach`.

**Protocol.** `session/protocol.go` frames server ↔ host traffic: a type byte, a 4-byte big-endian length, then a payload (JSON for control messages, raw bytes for terminal data, capped at `MaxFramePayload`). Bump `ProtocolVersion` for any incompatible change, but keep hello and its reply decodable across versions, so a server can still identify, and kill, a host running an older binary.

**Teardown.** End a pty session with `Kill()` (kill the child, then close the pty), never a bare `ptmx.Close()`: on macOS closing the master doesn't unblock a concurrent `Read()`, which leaks the read goroutine and, through the handler, its `WSClients` entry. Killing the child alone isn't enough on Linux, where other processes can keep the slave open (dash's `sh -c` forks the shell; jobs that ignore SIGHUP) and the kernel doesn't revoke the terminal: there the master is moved into the poller (`pollablePTY`) so `Close` really closes it and hangs up the slave. Never call `ptmx.Fd()` (it puts the master back in blocking mode, so `Close` waits for the `Read`); go through `SyscallConn` as `setWinsize` does. Likewise the host catches SIGHUP rather than `signal.Ignore`ing it, because an ignored signal stays ignored in the shell across exec. For a `session.Remote`, `Kill()` asks the host to end the session and `Close()` only drops the connection (a persistent host keeps running). `http.Server.Shutdown` doesn't wait for hijacked WebSockets, so `Serve` calls `Sessions.Shutdown()`: quick sessions end, persistent hosts keep running.

**Registry.** One JSON file per live persistent session at `~/.config/b3tty/sessions/<id>.json` (dir 0700, files 0600), written by the server through a temp file and rename once the host is up. It stores only what the host's hello reply can't give (`version`, `id`, `mode`, `socket`, `pid`, `created_at`) plus a persistent session's own `token`, which never reaches the host. The file is deleted when the host reports `exited` (logged as one `Info` line; ended sessions are kept nowhere else). A session whose connection merely drops keeps its file: the manager `reconnect`s and adopts it, lists it as not responding if its pid is still the host, or else logs it as ended and deletes the file, so it is never silently unlisted. Not after `Shutdown`, which drops those connections on purpose. An unknown `version` or malformed file is skipped with a warning and left in place. With an empty `RegistryDir`, as in most tests, there is no registry.

**Startup scan.** `Serve` runs `Sessions.ScanRegistry()` before listening (unless the lock file's pid is still alive: that server still owns the hosts). Each recorded host gets a hello: one that answers is adopted (persistent) or killed (quick, left by a development build); an old protocol version is listed as kill-only. If the hello fails, `checkHostProcess` decides from the pid's argv: gone or another process, the files are deleted (exit code unknown); still this session's host, it is listed as not responding, kill only, and killed by signal. Kill-only sessions are `unreachableSession`s that poll their pid. Leftover temp files and sockets with no registry file are removed.

**API.** `GET /sessions` lists; `POST /sessions` `{mode,nickname,profile,cols,rows}` creates a persistent session and returns it with its own `token` (`mode:"quick"` is a 400: a quick session needs its tab); `GET`/`PATCH {nickname}`/`DELETE /sessions/<name>` describe, rename and kill; `DELETE …?wait=1` waits up to `session.KILL_WAIT` and answers 200 with a `session.Ended` (exit code, `null` when unknown) instead of 204. Wherever a session is named (these routes, `/ws?session=`, `b3tty session kill`) an id is tried before a running session's nickname, and nicknames may not look like an id. `/ws?session=` attaches only to a persistent, non-kill-only session, checked before the upgrade (404/409 with a reason).

**Tokens.** `/` and `/ws` accept a persistent session's own token, but only with `?session=` naming that session (`pageTokenValid`); REST routes take only the run token. A tab gets the run token from the `attached` message (`runToken`), not from the page config, because a tab that reconnects after a server restart without reloading still has its old page. `attached` also carries `sessionToken` when the tab authenticated with the run token, so the tab can swap it into its URL. `/background` accepts any live session's token, since the image URL names no session and that token already gets the run token. Killing a session deletes its token with it.

**CLI.** `b3tty session list|kill` use the API when a server runs, and otherwise `session.ListRegistry`/`session.KillFromRegistry`, which judge each host as the startup scan does but change nothing except the session being killed (no cleanup on list: sessions are Docker-like). Offline kill: a host that answers gets `kill`; old-version and not-responding hosts get SIGTERM, then SIGKILL after `session.TERM_GRACE`; a gone host only loses its files. Every signal is preceded by `checkHostProcess`, so a reused pid is never signalled. The exit code is printed, never logged to a file.

**Tests.** The session package's own tests use its internals and run hosts in-process or, through `TestMain`, as the re-executed test binary. `src`'s handler tests can't reach those internals: they use `testhooks.go` (`SpawnInProcessHost`, `Remote.DropConnection`, `Manager.AdoptKillOnly`) and `session/sessiontest`, and `src/main_test.go` turns the test binary into a host the same way. A helper both need is duplicated, since a test inside `session` can't import `sessiontest`. Add a hook to `testhooks.go` only when a `src` test can't get there through the exported API.

## Themes

- Three sources with precedence **built-in > installed > user**. Always look names up through `ResolveTheme` / `(ts).resolveTheme`.
- Built-ins (`default_themes/*.json`) and installed themes are never copied into `ts.Themes` or conf.yaml's `themes:`, which hold user themes only. Only user themes can be edited or exported; any theme can be copied into a new user theme.
- The Themes menu (`available-themes:` / `ts.AvailableThemes`) is a separate ordered list of names from any source. With no `available-themes` key it is seeded from the `themes:` names. A first install of a package adds its theme to the menu (`AddInstalledThemeToMenu`); an upgrade or reinstall never does, so a theme the user took out stays out.
- With no resolvable `theme:`, b3tty falls back to `default-theme:`, then to no theme (xterm.js defaults).
- A user theme gains a `package:` block (its stable UUID and metadata) on first export; config writers carry it over from disk, and it never appears in JSON.
- `.b3theme` packages are untrusted zip input: size/entry limits, entries read by name and never extracted, `DisallowUnknownFields`, colors and image type validated, https-only `repo`. Installed packages live in `~/.config/b3tty/plugins` (`installed.json` + `themes/<sha256>/package.b3theme`); `LoadThemes(true)` re-hashes them (server start, `/reload-themes`), other CLI commands skip that.
- Background images are validated on every request (extension *and* sniffed content type; SVG excluded). `/background?theme=<name>` is per-theme because browsers reuse an already-loaded image for the same URL; the client also adds `v=<hash of path>` for edited paths.

## Client

**Components** (`src/client/components/`, one `<b3tty-*>` element per file; `index.ts` defines all of them and re-exports their interfaces and type guards):

- Only the class and `customElements.define` go inside the file's `typeof HTMLElement !== "undefined"` guard, so the module imports under `bun test` (which has no DOM).
- Because components can't be tested, any component with real state keeps it in a DOM-free `<component>-state.ts` reducer with its own `.test.ts`. The pattern: listeners and server responses dispatch actions through `#dispatch`; the reducer returns the *same object* for an action that doesn't apply (callers use that to decide whether to send a request); `#render()` sets every input, button, and message from state, writing input values only when they differ.
- Static shadow-DOM structure is built once from template strings of hard-coded values; user data is set later via `textContent`, input values, and properties — never interpolated into markup.
- Shared helpers: one owned by a component lives in and is exported from that component's file (e.g. palette-card helpers); one with no owner gets a small module named for its concern (`overlay.ts`, `prompt-layer.ts`, `theme-file-dialog.ts`). No catch-all utils module.
- Lists that change while open are updated in place, keyed by name or id, never rebuilt: the theme editor's cards (each in a padding-free `.card-slot`, so `list-motion.ts` can animate only the themes added or removed, never on opening nor under reduced motion) and the session manager's rows.
- Styles: every component starts its style block with `${DESIGN_TOKENS}${BASE_STYLES}` from `design.ts` and uses tokens rather than raw values (layout dimensions excepted). Shared CSS belongs in `design.ts`.
- Overlays close only through their own `close()`, which ends with `closeOverlay` so `terminal.ts` refocuses the terminal; dialogs stacked on another overlay (theme import/export) use `closeStackedOverlay`. Dialogs close via their buttons — the command palette (Escape/backdrop) is the exception.
- Overlays are wired outside the menu-bar block in `terminal.ts`, because the menu bar can be disabled and the command palette (Ctrl+Shift+;) must still reach them. Command ids starting `open:` leave focus with the opened overlay.
- `<b3tty-dialog>` is the one notice that isn't a menu overlay: it closes with `hide()`, never `closeOverlay`, and its optional action button (Re-attach, Retry) dispatches `b3tty-dialog-action`. `<b3tty-session-badge>` is a non-interactive status line (reconnecting).
- When adding a component or preview card, update `index.ts` and the `COMPONENTS` list in `design-system/build.ts`.

**terminal.ts:**
- Keep testable logic in exported pure functions (tested in `terminal.test.ts`).
- All runtime theme changes go through `applyResolvedTheme`. A background image is shown only after an `Image` probe confirms it loads.
- `allowTransparency` is always on so switching to an image theme needs no reload.
- Ligatures are pure CSS (`font-feature-settings` on `.xterm-rows`); no character joiner or addon is needed with the DOM renderer.
- Translucent shades (`shade-swap.ts`) are the one place b3tty edits xterm's rendered rows: the DOM renderer has no per-cell styling hook and rebuilds a row's spans on every redraw, so a MutationObserver on `.xterm-rows` re-wraps ░▒▓ runs before paint. The characters stay inside the span (only their glyph is hidden) so xterm's own cell widths are kept. An xterm upgrade that changes the DOM renderer can break it.
- The version comes from bun's `--define __B3TTY_VERSION__` (declared in `global.d.ts`), not from `window.B3TTY`.

**Sessions in the client:**
- The tab's connection lives in `connection-state.ts`, a DOM-free reducer plus pure helpers, tested in `connection-state.test.ts`. `main()` only dispatches socket events into it and acts on transitions. `socket` is replaced on every reconnect, so input, resizes and `initTerm` go through the `currentSocket` wrapper.
- A quick tab connects once. A persistent tab reconnects with backoff, giving up after `MAX_RECONNECT_ATTEMPTS` with a Retry dialog, except after `taken-over`, which waits for the user's Re-attach so two tabs can't keep taking a session from each other. A tab with no `?session=` becomes persistent on an `attached` whose session is persistent (default-session).
- On `attached`: `setApiToken(runToken)`, `term.reset()`, then the replay, prefixed with the alternate-screen sequence when `replayStartsInAltScreen` says it starts there. Keyboard input (`gatedSocket`) is dropped until xterm's write callback for the replay: the replay holds queries programs sent long ago (DA, cursor position, colors, mode reports), and xterm answers them through `onData`, which would type the answers into whatever runs now. The same callback does the resize nudge (one row fewer, then back) so full-screen programs redraw.
- The URL is rewritten (`replaceState`) to name the session by id, with the `sessionToken` in place of the run token when `attached` carries one, so reloads and bookmarks re-attach and a rename can't strand the tab. The nickname becomes `document.title`, and the profile label comes from the session's `profile` (`profileLabel`), since a persistent tab's URL doesn't name a profile.
- When `acceptsInput` turns false (taken over, reconnecting, disconnected, ended), `setTerminalActive` disables stdin and hides the cursor (DECTCEM) so a dead tab doesn't look live; going live writes DECTCEM on again, since `term.reset()` leaves a hidden cursor hidden. The taken-over and disconnected dialogs are `dismissable: false`: their action is the only way out.
- New tabs: the Session menu and the palette's Sessions group run `PaletteActions`, and the session manager's Attach dispatches `b3tty-attach-session`; all of them end in `openSessionTab`, never replacing the current tab. It `window.open`s a blank tab synchronously in the handler (pop-up blockers), then points it at the session once its request succeeds (`POST /sessions`; for quick, a `GET /sessions` reachability check; for attach, `prepareAttach` re-checking the list), or closes it and shows the dialog. A persistent tab's session token opens nothing else, so every new-tab URL other than a just-created persistent session's uses the run token.
- `<b3tty-session-manager>` lists `GET /sessions`, then follows the sessions broadcast (`update()`). Take-over and End are confirmed in the row; an ended row stays "ending…" until the broadcast drops it. Without the element on the page, `openSessionManager` is undefined, which hides Attach to Session… (`menuBar.sessionManager`) and leaves `attach:session` out of the palette.

## Security

- `terminal.tmpl`/`setup.tmpl` use `html/template`; `ConfigJSON` is deliberately `template.JS`.
- API routes require `Authorization: Bearer <token>` (the run token only). `/`, `/ws`, and `/background` take `?token=` and check it themselves, `/ws` before upgrading; they also accept a persistent session's own token (see Sessions → Tokens), which therefore grants full access until the session ends. The run token goes only to a WebSocket already validated, never into a page or an error. Only `/assets/` and `/dist/` are public; no-auth mode leaves the token empty.
- Mutating handlers also enforce `Sec-Fetch-Site: same-origin`. A missing header passes, so this stops other websites only — the token is what stops local programs.
- Token comparisons are constant-time; `/` adds exponential backoff on failures. Logged URLs go through `redactedURL`.

## Logging and debug

Use `logger.Info/Warn/Error/Fatal/Debug` in `src`, `src/session` and `start.go`; other CLI subcommands use `cmdLog` (no timestamps). `b3tty start --debug` enables `[DEBUG]` server logs and client console timing.

## CI

`ci.yml` runs test, test-race, format-check, and lint on PRs to `main`; `tag.yml` tags `v<VERSION>` on push to `main` when `VERSION` changed.

## Keeping docs current

Update README.md and this file when a change alters behavior they describe. Keep this file at the level above: conventions, invariants, and non-obvious reasons. Don't add per-function or per-field details that the code already shows.
