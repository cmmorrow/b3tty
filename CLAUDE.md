# CLAUDE.md

Guidance for Claude Code when working in this repository.

b3tty is a browser-based terminal emulator: a Go HTTP server bridges a pty to the browser over WebSockets, and xterm.js renders it. The Go side is a Cobra CLI (`cmd/`) plus the server (`src/`); the client is TypeScript bundled by bun (`src/client/`).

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
go test -v ./src -run TestName   # single Go test
```

`src/dist` must exist before Go compiles — the `//go:embed dist` directive requires it — so run `make client` before `go test` on a fresh checkout.

## Layout

- `main.go` → `cmd.Execute()`
- `cmd/` — CLI: `root.go` (config loading, shared state), `start.go` (server), `profile.go`, `settings.go`, `theme.go`, `session_host.go` (hidden `session-host`). Only `cmd/settings_test.go` has tests.
- `src/` — server, one concern per file:
  - `serve.go` — `TerminalServer`, `Serve`, `newMux`, `apiRoutes`, CSP headers, embeds
  - handlers: `display_handler.go` (`/`, `/background`, auth helpers), `terminal_handler.go` (`/ws`, bridged to a `Session` from `session.go`), `session_handler.go` (`/sessions` API, sessions broadcast, session-token checks), `theme_handler.go`, `theme_manage_handler.go` (import/copy/delete/reload), `profile_handler.go`, `settings_handler.go` (and WebSocket broadcasts), `setup_handler.go` (first-run page)
  - sessions: `session.go` (`Session`, `localSession`), `session_buffer.go` (replay buffer), `session_protocol.go` (codec), `session_host.go` (host logic, socket placement), `session_host_process.go` (the host process and `SpawnSessionHost`), `session_remote.go` (`RemoteSession`, the server's client of a host), `session_manager.go` (`SessionManager`, the live-session table), `session_registry.go` (registry files), `session_scan.go` (startup scan, kill-only sessions), `session_procargs_*.go` (reading another process's argv)
  - themes: `theme_catalog.go` (lookup across sources, `LoadThemeState`), `theme_package.go` (`.b3theme` export/import), `plugin_store.go` (installed packages on disk), `theme_ops.go` (operations shared by the handlers and the CLI)
  - `config.go` (typed config + all config-writing functions), `models.go` (data types), `defaults.go` (constants), `utils.go`, `lock.go`, `logger.go`, `asset_compression.go`
  - `templates/` (`terminal.tmpl`, `setup.tmpl`), `default_themes/*.json` (the two built-in themes, b3tty-dark and b3tty-light, which the setup page offers), `assets/` (hand-authored static files, committed), `dist/` (bun output, gitignored)
- `scripts/export-legacy-themes.sh` — exports the themes removed from the built-ins in 1.14.0 as `.b3theme` packages (built-ins can't be exported, so it re-adds them as user themes in a scratch HOME first)
- `src/client/` — `terminal.ts` (entry: xterm setup, WebSocket, event wiring), `api.ts` (all HTTP calls), `types.ts`, `validators.ts`, `design.ts` (design tokens and shared CSS), `command-search.ts`, `shade-swap.ts`, `components/` (web components), `design-system/` (design-system artifact build)

## Server

**Config.** Viper only *locates* the config file (`~/.config/b3tty/conf.yaml` or `/etc/b3tty/`). Values are read by `src.LoadConfig`, one typed `yaml.v3` decode with `KnownFields(true)`, so unknown keys and wrong types fail with a line number. Precedence (CLI flag > config file > default) works by pre-seeding the `Config` with flag values before decoding, since yaml.v3 leaves absent keys untouched; each setting then needs only a `!startCmd.Flags().Changed(...)` guard. `ConfigKeys` exists only to tell an explicit zero from an absent key. A decode error is a warning for most commands but fatal for `start`.

**Writing config.** Every writer in `config.go` goes through `loadConfigMap`/`writeConfigMap` (preserving other top-level keys) and holds `configFileMu` — which only guards within one process, not a CLI command racing the server. YAML keys are hyphenated (`working-directory`, `selection-background`) and must match the struct `yaml:` tags, or the next start rejects the file. Store structs directly rather than hand-built maps so new fields can't be dropped.

**Shared state.** `TerminalServer` is shared by every request goroutine. `StateMu` guards the fields handlers mutate (`Client`, `Theme`, `Profiles`, `Themes`, `InstalledThemes`, `AvailableThemes`, `DefaultTheme`, `ActiveTheme`, `ProfileName`); hold it only long enough to copy values out — never across template execution, JSON encoding, or file I/O. Fields set before `Serve()` and never changed (`Server`, `ConfigFile`, `Plugins`, `NoBrowser`, `ShowMenubar`, `Version`, …) need no lock. `Sessions` (the `SessionManager`) has its own mutex, held the same way: never across I/O to a host.

**Restart-only settings.** Server settings (port, no-auth, no-browser, show-menubar) are persisted by `POST /settings` and `b3tty settings set` but apply only on restart. Terminal settings (fonts, ligatures, translucent shades, rows/columns, auto-resize) are applied live and broadcast to open sessions. `default-session` (quick|persistent) is read by `/ws` when a tab names no session, so it affects only tabs opened afterwards and never converts an open session; its YAML type (`DefaultSessionMode`) rejects other values at decode, with the line. `/ws?mode=quick` (New Quick Session) overrides it; any other `mode` is a 400 before the upgrade.

**Adding an API endpoint.** Add it to `apiRoutes()` in `serve.go`, not directly to `newMux`: that wraps it in `requireToken` and `TestNewMuxRequiresTokenOnEveryAPIRoute` covers it. Mutating handlers must also call `requireSameOrigin`. Add the client call to `api.ts` (via `apiFetch`) and the same export to `design-system/mock-api.ts`. Return validation failures as a 400 with a plain-text reason (`http.Error`); the client shows that text.

**WebSocket protocol (`/ws?cols=&rows=&token=[&session=]`).** pty output → binary messages; keyboard input → text; resize → JSON `{type:"resize",cols,rows}`. Server → browser control messages are JSON. Broadcasts to every tab: `{type:"theme"|"settings"|"themes",…}` (`broadcastTheme`/`broadcastSettings`/`broadcastThemeLists`) and `{type:"sessions",sessions:[…]}` (`broadcastSessions`, run by the manager's `OnChange` on create, rename, attach, detach and removal; metadata only, never output or tokens). To one tab, about its own session, `{type:"session",state}`: `attached` (before the replay, which is always the next binary message, even empty, with the session, `altScreen` when the replay leaves the alternate screen on, for a persistent one `runToken`, and, when the tab authenticated with the run token (the session manager's Attach, or a session `default-session` made this `/ws` create), the session's own `sessionToken`), `taken-over` (sent before its WebSocket closes; the tab must not reconnect), `exited` (with `code`, -1 for a signal), `disconnected` (the server lost the host; not sent while the server is shutting down, when dropping host connections is deliberate). Every write to a connection holds that `wsClient`'s mutex.

**Session API.** `GET /sessions` lists; `POST /sessions` `{mode,nickname,profile,cols,rows}` creates a persistent session and returns it with its own `token` (`mode:"quick"` is a 400: a quick session belongs to the tab whose `/ws` opened it); `GET`/`PATCH {nickname}`/`DELETE /sessions/<name>` describe, rename and kill. Wherever a session is named (these routes and `/ws?session=`) an id is tried before a running session's nickname; nicknames may not look like an id. `/ws?session=` attaches only to a persistent, non-kill-only session, checked before the upgrade (404/409 with a reason).

**Session tokens.** `/` and `/ws` accept a persistent session's own token, but only with `?session=` naming that session (`pageTokenValid`); REST routes take only the run token. The exchange is the `runToken` in the `attached` message, not the page config, because a tab that reconnects after a server restart without reloading still has its old page: only the attach can hand it the new run token. `/background` accepts any live session's token, since the image URL names no session and that token already gets the run token. Killing a session deletes its token with it.

**Sessions.** `terminalHandler` is only a WebSocket ↔ `Session` bridge (`session.go`); it gets every session from `ts.Sessions` and never touches a pty. The manager spawns a host per session and talks to it through a `RemoteSession`, removes a session when its host reports `exited` or its connection drops, keeps nicknames unique among running sessions, and lets a new attach take a session over (the displaced client's callback closes its WebSocket). If a quick session's host can't be spawned it runs in-process as a `localSession`, with a warning; a persistent one fails instead, since it couldn't outlive the server. `localSession` owns the pty and child, runs the profile's startup commands once at creation, and reads the pty continuously even with nothing attached (an unread pty blocks the shell). A persistent session keeps recent output in a byte-capped `outputBuffer` (`session_buffer.go`) whose front is trimmed only where its escape/UTF-8 parser is in ground state; a quick one keeps only what arrives before its first `Attach`. A `/ws` without `session` creates a quick session, which closing the WebSocket kills (or, with `default-session: persistent`, a persistent one at the tab's size, falling back to quick if its host can't be spawned); closing an attached persistent tab only detaches it (`Detach`, never `Kill`), and a tab that was taken over does neither.

**Session protocol.** `session_protocol.go` is the codec the server and a session-host process will speak over a Unix socket: a type byte, a 4-byte big-endian length, then a payload (JSON for control messages, raw bytes for terminal data, capped at `MaxFramePayload`). Bump `ProtocolVersion` for any incompatible change, but keep hello and its reply decodable across versions so a server can still identify, and kill, a host running an older binary.

**Session host.** `b3tty session-host` (hidden) is the same binary re-executed to own one session behind `~/.config/b3tty/sessions/<id>.sock` (or a private dir under `$XDG_RUNTIME_DIR`/`$TMPDIR` when that path exceeds `sun_path`). `SpawnSessionHost` starts it with `setsid`, writes its spec as JSON on stdin (never argv or env, and never the auth token; only `--id <id>` goes in argv, so a recorded pid can be told from a reused one), and hands it an owner socket on fd 3; a quick host exits when that socket hits EOF, so it dies with the server even on SIGKILL. The host path must stay light: `initConfig` skips it, and package-level init anywhere in `src` is paid by every host (asset compression is lazy for that reason). The host never writes registry files; that is the server's job.

**Session registry.** One JSON file per live session, quick and persistent, at `~/.config/b3tty/sessions/<id>.json` (dir 0700, files 0600), written by the server through a temp file and rename once the host is up, and deleted when the host reports `exited` (logged as one `Info` line; ended sessions are kept nowhere else) or, for a quick session, when its connection ends. A persistent session whose connection merely drops keeps its file, since its host may still be running: the manager dials it again (`reconnect`) and adopts it, lists it as not responding if its pid is still the host, or else logs it as ended and deletes the file, so it is never unlisted. Not after `Shutdown`, which drops those connections on purpose. It stores only what can't come from the host's hello reply (`version`, `id`, `mode`, `socket`, `pid`, `created_at`) plus a persistent session's own `token` (`SessionManager.ValidSessionToken`), which never reaches the host: not in argv, env or the spawn spec. An unknown `version` or malformed file is skipped with a warning and left in place. The manager keeps no registry when `RegistryDir` is empty, as in most tests.

**Startup scan.** `Serve` runs `Sessions.ScanRegistry()` before listening (unless the lock file's pid is still alive, since the scan ends quick sessions). Each recorded host gets a hello: one that answers is adopted (persistent) or killed (quick, which shouldn't have outlived its server); an old protocol version is listed as kill-only. If the hello fails, `checkHostProcess` decides from the pid's argv: gone or another process, the file is deleted ("ended while the server was down, exit code unknown"); still this session's host, it is listed as not responding, kill only, and killed by signal. Kill-only sessions are `unreachableSession`s that poll their pid; `SessionInfo.State` reports them alongside attached and detached. Leftover temp files and sockets with no registry file are removed.

**Session teardown.** End sessions with `Kill()` (kill the child, then close the pty), never a bare `ptmx.Close()`: on macOS closing the master doesn't unblock a concurrent `Read()`, which leaks the read goroutine and, through the handler, its `WSClients` entry. For a `RemoteSession`, `Kill()` asks the host to end the session and `Close()` only drops the connection (a persistent host keeps running). On shutdown `Serve` calls `Sessions.Shutdown()`, since `http.Server.Shutdown` doesn't wait for hijacked WebSockets: quick hosts end, persistent ones keep running.

**Lock file.** `~/.config/b3tty/b3tty.lock` (port, pid, token, protocol; mode 0600) is how CLI commands find and authenticate to a running server (`postToRunningServer`), which they notify best-effort after changing config.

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
- The theme editor's list is updated in place, not rebuilt: cards are kept by theme name, each in a padding-free `.card-slot`, so `list-motion.ts` can animate only the themes added or removed (never on opening, nor under reduced motion).
- Styles: every component starts its style block with `${DESIGN_TOKENS}${BASE_STYLES}` from `design.ts` and uses tokens rather than raw values (layout dimensions excepted). Shared CSS belongs in `design.ts`.
- Overlays close only through their own `close()`, which ends with `closeOverlay` so `terminal.ts` refocuses the terminal; dialogs stacked on another overlay (theme import/export) use `closeStackedOverlay`. Dialogs close via their buttons — the command palette (Escape/backdrop) is the exception.
- Overlays are wired outside the menu-bar block in `terminal.ts`, because the menu bar can be disabled and the command palette (Ctrl+Shift+;) must still reach them. Command ids starting `open:` leave focus with the opened overlay.
- The Session menu and the palette's Sessions group run `PaletteActions` (`newPersistentSession`, `newQuickSession`, `openSessionManager`). New sessions always open in a new tab, never replacing the current one; both go through `openSessionTab`, which `window.open`s a blank tab synchronously in the handler (pop-up blockers), then points it at the session once its request (`POST /sessions`, or for a quick session a `GET /sessions` reachability check) succeeds, or closes it and shows the dialog. Its URL comes from `persistentSessionUrl` (the session's own token) or `quickSessionUrl`/`newTabSearch` (the run token, since a persistent tab's session token opens nothing else). While `openSessionManager` is undefined (no `<b3tty-session-manager>` on the page), Attach to Session… is hidden (`menuBar.sessionManager`) and `attach:session` is left out of the palette.
- `<b3tty-session-manager>` lists `GET /sessions` and then follows the sessions broadcast (`update()`), keeping rows by id. Attach doesn't open the tab itself: it dispatches `b3tty-attach-session` synchronously in the click so `terminal.ts` can `openSessionTab` (pop-up blockers), whose prepare step re-checks the list (`prepareAttach`). GET /sessions never returns tokens, so the tab opens with the run token (`attachSessionUrl`) and swaps it for the session's own `sessionToken` from `attached`. Take-over and End are confirmed in the row; an ended row stays "ending…" until the broadcast drops it.
- `<b3tty-dialog>` is the one notice that isn't a menu overlay: it closes with `hide()`, never `closeOverlay`, and its optional action button (Re-attach, Retry) dispatches `b3tty-dialog-action`. `<b3tty-session-badge>` is a non-interactive status line (reconnecting).
- When adding a component or preview card, update `index.ts` and the `COMPONENTS` list in `design-system/build.ts`.

**terminal.ts:**
- Keep testable logic in exported pure functions (tested in `terminal.test.ts`).
- All runtime theme changes go through `applyResolvedTheme`. A background image is shown only after an `Image` probe confirms it loads.
- `allowTransparency` is always on so switching to an image theme needs no reload.
- Ligatures are pure CSS (`font-feature-settings` on `.xterm-rows`); no character joiner or addon is needed with the DOM renderer.
- Translucent shades (`shade-swap.ts`) are the one place b3tty edits xterm's rendered rows: the DOM renderer has no per-cell styling hook and rebuilds a row's spans on every redraw, so a MutationObserver on `.xterm-rows` re-wraps ░▒▓ runs before paint. The characters stay inside the span (only their glyph is hidden) so xterm's own cell widths are kept. An xterm upgrade that changes the DOM renderer can break it.
- The tab's connection lives in `connection-state.ts`: a DOM-free reducer (connecting, attached, reconnecting, taken-over, ended, disconnected, closed) plus the pure session-URL, backoff, replay and resize-nudge helpers, tested in `connection-state.test.ts`. `main()` only dispatches socket events into it and acts on transitions; `socket` is replaced on every reconnect, so input, resizes and `initTerm` go through the `currentSocket` wrapper. A tab with no `?session=` becomes persistent on an `attached` whose session is persistent (default-session), and puts the `sessionToken` in its URL in place of the run token. A quick tab connects once; a persistent tab reconnects with backoff (giving up after `MAX_RECONNECT_ATTEMPTS` with a Retry dialog), except after `taken-over`, which waits for the user's Re-attach so two tabs can't keep taking a session from each other.
- On `attached`: `setApiToken(runToken)`, `term.reset()`, then the next binary message is the replay, prefixed with the alternate-screen sequence when `replayStartsInAltScreen` says it starts there (the replay's first toggle decides; with none, the server's `altScreen`). Keyboard input (`gatedSocket`) is dropped until xterm's write callback for the replay: the replay holds queries programs sent long ago (DA, cursor position, colors, mode reports), and xterm answers them through `onData`, which would type the answers into whatever runs now. The URL is rewritten (`replaceState`) to name the session by id, keeping its token, so reloads and bookmarks re-attach and a rename can't strand the tab; the nickname becomes `document.title`. The resize nudge (one row fewer, then back) is client-side, from that same write callback, so full-screen programs redraw. The profile label comes from the attached session's `profile` (`profileLabel`), since a persistent tab's URL doesn't name the profile the page was rendered for.
- When `acceptsInput` turns false (taken over, reconnecting, disconnected, ended), `setTerminalActive` disables stdin and hides the cursor (DECTCEM) so a dead tab doesn't look live; going live writes DECTCEM on again, since xterm's `term.reset()` leaves a hidden cursor hidden. The taken-over and disconnected dialogs have no OK (`dismissable: false`): their action is the only way out.
- The version comes from bun's `--define __B3TTY_VERSION__` (declared in `global.d.ts`), not from `window.B3TTY`.

## Security

- `terminal.tmpl`/`setup.tmpl` use `html/template`; `ConfigJSON` is deliberately `template.JS`.
- API routes require `Authorization: Bearer <token>` (the run token only). `/`, `/ws`, and `/background` take `?token=` and check it themselves, `/ws` before upgrading; they also accept a persistent session's own token (see Session tokens), which therefore grants full access until the session ends. The run token goes only to a WebSocket already validated, never into a page or an error. Only `/assets/` and `/dist/` are public; no-auth mode leaves the token empty.
- Mutating handlers also enforce `Sec-Fetch-Site: same-origin`. A missing header passes, so this stops other websites only — the token is what stops local programs.
- Token comparisons are constant-time; `/` adds exponential backoff on failures. Logged URLs go through `redactedURL`.

## Logging and debug

Use `src.Info/Warn/Error/Fatal/Debug` in `src` and `start.go`; other CLI subcommands use `cmdLog` (no timestamps). `b3tty start --debug` enables `[DEBUG]` server logs and client console timing.

## CI

`ci.yml` runs test, test-race, format-check, and lint on PRs to `main`; `tag.yml` tags `v<VERSION>` on push to `main` when `VERSION` changed.

## Keeping docs current

Update README.md and this file when a change alters behavior they describe. Keep this file at the level above: conventions, invariants, and non-obvious reasons. Don't add per-function or per-field details that the code already shows.
