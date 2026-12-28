# b3tty

A better, browser-based terminal emulator.

## Description

b3tty is a terminal emulator accessible entirely from your web browser. It is built using xterm.js which provides the terminal look and feel using Javascript and CSS. A small web server acts as a proxy between a psuedo terminal and the browser, which communicates over web sockets.

The terminal appearance and server can be configured with a configuration yaml file or command-line flags. Use the following command to display available server and terminal configuration options:

```bash
b3tty start --help
```

### Features

* Customizable themes, shareable as .b3theme packages that others can install
* User defined profiles
* Persistent sessions that keep running when the tab closes or the server restarts
* In-browser menu bar for switching themes and profiles at runtime
* Command palette (Ctrl+Shift+;) for keyboard access to themes, profiles, and settings
* Mouse support
* Auto-fit and resizing
* Background image support
* Inline image rendering
* URL links
* TLS support

## Installation

**NOTE: b3tty is not compatible with Windows.**

### Requirements

* A machine running Linux or MacOS.
* Your favorite web browser.
* git and familiarity with using git.
* Go version 1.25 or higher.
* [bun](https://bun.sh) — used to bundle the frontend TypeScript (`src/client/terminal.ts` → `src/assets/terminal.min.js`)

### Steps

1. Open a new terminal window.
2. b3tty does not ship as a binary. To install b3tty, clone the repo at [https://github.com/cmmorrow/b3tty.git](https://github.com/cmmorrow/b3tty.git).
3. In the root b3tty directory, run `make setup` to install the bun dependencies.
4. After installing the bun dependencies, run `make build` to build b3tty for your system. This will first bundle the frontend JavaScript with bun, then compile the Go binary.
   * To format frontend source files before building, run `make format`. To check formatting without modifying files (e.g. in CI), run `make format-check`.
4. Make the b3tty binary executable with `chmod u+x b3tty`.
5. Either copy the b3tty binary to a directory in your `$PATH` such as /usr/local/bin, or create a symlink to the betty executable that is in your `$PATH`.

## Usage

To start using b3tty, first make sure the executable works by running `b3tty --version`. To start the server with default options, run `b3tty start`. To see the available command-line options when starting the server, run `b3tty start --help`.

When the b3tty server is started, the output should look something like the output below:

```bash
> b3tty start
2024/10/14 00:49:12 [INFO ] http server started on http://localhost:8080/?token=2uzc8uFR7o5yUDy9
```

Log output uses level prefixes to make it easier to identify the nature of each message:

| Level     | Color      | Meaning                                          |
|-----------|------------|--------------------------------------------------|
| `[INFO ]` | Cyan       | Normal operational messages                      |
| `[WARN ]` | Yellow     | Rejected requests, recoverable conditions        |
| `[ERROR]` | Red        | Handler errors that did not stop the server      |
| `[FATAL]` | Bold red   | Unrecoverable errors — server exits immediately  |
| `[DEBUG]` | Magenta    | Verbose diagnostics, only shown with `--debug`   |

Colors are shown when output is an interactive terminal and suppressed when piped or redirected.

## First-run setup

When b3tty starts and no config file is found, it opens a theme selector in the browser instead of the terminal. The selector presents two built-in themes — **Dark** and **Light** — as visual previews, along with a **No theme** option to skip and configure one manually later.

Selecting a theme and clicking **OK** writes a `conf.yaml` file to `~/.config/b3tty/` that makes the chosen theme the active theme, the default theme, and the first entry in the Themes menu, then reloads the page to start the terminal. Choosing **No theme** writes a `conf.yaml` with no theme, and the terminal starts with xterm.js's own colors.

Once a config file exists, the setup page is never shown again. To return to the theme selector, delete or move the config file before restarting b3tty.

## Configuration

b3tty can be configured via a yaml file specified on startup with the command `b3tty start --config <file path>`. Themes, profiles, font, font size, and terminal dimensions can only be specified in the config file. The config file is a yaml file and b3tty isn't picky about the file name or path, however, it's recommended to name the file b3tty.yaml and place it in ~/.config/b3tty.

When a config file is provided, b3tty validates it on startup before the server starts. Any unknown keys or fields with the wrong data type are reported with the line number where the problem occurs, and the server will not start until the config file is corrected. An example config yaml file can be seen below:

```yaml
server:
  tls: true
  cert-file: "/path/to/cert/file"
  key-file: "/path/to/key/file"
  no-auth: false
  no-browser: false
terminal:
  font-family: "MesloLGS Nerd Font Mono"
  font-size: 16
  rows: 30
profiles:
  projects:
    working-directory: "~/projects"
    title: "Project Development"
    shell: "/bin/fish"
theme: "my-theme"
default-theme: "b3tty-dark"
available-themes:
  - "my-theme"
  - "b3tty-dark"
themes:
  my-theme:
    black: "#14181d"
    bright-black: "#404040"
    red: "#eb5a4b"
    bright-red: "#ee837b"
    green: "#c6d173"
    bright-green: "#dff06c"
    yellow: "#e6ce6c"
    bright-yellow: "#fdf699"
    blue: "#5998db"
    bright-blue: "#8ccdfa"
    magenta: "#e68c8c"
    bright-magenta: "#f3b7b9"
    cyan: "#b2e7d4"
    bright-cyan: "#b2e7d4"
    white: "#fefefe"
    bright-white: "#feffff"
    foreground: "#dbdbdb"
    background: "#15191e"
    cursor: "#dbdbdb"
    cursor-accent: "#15191e"
    selection-foreground: "#000000"
    selection-background: "#bad5fb"
```

### Config file schema

The config file is a YAML document with seven top-level keys. All keys are optional; omitting a section leaves those settings at their defaults.

#### `server`

Controls how the HTTP/WebSocket server is started.

| Key | Type | Default | Description |
|-----|------|---------|-------------|
| `tls` | bool | `false` | Enable HTTPS/WSS. Requires `cert-file` and `key-file`. Changes the default port from 8080 to 8443 when `true`. |
| `cert-file` | string | `""` | Path to the TLS certificate file. Required when `tls: true`. |
| `key-file` | string | `""` | Path to the TLS private key file. Required when `tls: true`. |
| `no-auth` | bool | `false` | Disable the access-token requirement. Reduces security posture — use only in trusted environments. |
| `no-browser` | bool | `false` | Suppress automatically opening b3tty in the default browser on startup. |
| `port` | int | `8080` (`8443` with TLS) | The TCP port the server listens on. |

#### `terminal`

Controls the appearance and dimensions of the terminal.

| Key | Type | Default | Description |
|-----|------|---------|-------------|
| `font-family` | string | `"monospace"` | The font used in the terminal. Multi-word names (e.g. `"Fira Code"`) are supported. Note: the font must be available in the browser. Safari only lets web pages use fonts that come with macOS, so a font you installed yourself (for example a Nerd Font in `~/Library/Fonts`) isn't used there and the terminal falls back to a system monospace font; Chrome and Firefox use installed fonts. |
| `font-size` | int | `14` | Terminal font size in pixels. |
| `ligatures` | bool | `false` | Show the font's ligatures (for example `->` drawn as an arrow) when the font has them, such as Fira Code or JetBrains Mono. Off unless you turn it on; a font without ligatures looks the same either way. Can also be changed with `b3tty settings set --ligatures` (or `--ligatures=false`) or in the Settings editor's Terminal tab, and takes effect in open sessions immediately. In Safari, ligatures only show with a font that comes with macOS (see `font-family`). |
| `translucent-shades` | bool | `false` | Draw the shade characters `░`, `▒`, and `▓` (U+2591–U+2593, CP437 0xB0–0xB2) as solid blocks of the text color at 25%, 50%, and 75% opacity, instead of the font's dithered patterns. With a background-image theme, the image shows through them. Copied text keeps the original characters. Can also be changed with `b3tty settings set --translucent-shades` (or `--translucent-shades=false`) or in the Settings editor's Terminal tab, and takes effect in open sessions immediately. |
| `default-session` | string | `auto` | What a tab opens when its URL names no session: `quick` (a quick session), `new` (a new persistent session) or `auto` (re-attach to the persistent session most recently left by a tab, or a new one if none is free; see [Sessions](#sessions)). Any other value is rejected when b3tty starts. Can also be set with `b3tty start --default-session`, `b3tty settings set --default-session`, or in the Settings editor's Terminal tab (**New Tabs Open**). A change applies to tabs opened afterwards; open sessions keep their kind. |
| `rows` | int | `24` | Number of terminal rows. |
| `columns` | int | `0` | Number of terminal columns. `0` means auto-fit to the browser window width. |

#### `theme`

The name of the active theme, e.g. `theme: "my-theme"`. It can be a built-in theme (see [Built-in themes](#built-in-themes)), an installed theme (see [Installing themes](#installing-themes)), or one of your own under `themes`. If the name doesn't match any theme, b3tty logs a warning and uses `default-theme` instead. Omit this key (or leave it empty) to use `default-theme`.

#### `default-theme`

The theme to fall back on when `theme` is missing or names a theme that no longer exists. Like `theme`, it can be a theme of any kind. The first-run setup page sets it. When neither `theme` nor `default-theme` names a theme, no theme is applied and the terminal uses xterm.js's own colors.

#### `available-themes`

The list of themes shown in the menu bar's **Themes** menu and as `theme:<name>` commands in the command palette, in the order given. Entries can be built-in, installed, or your own themes. Picking a theme in the Theme Selector, creating or copying one in the theme editor, installing a theme package, or running `b3tty theme set` adds it to the end of the list; to remove or reorder entries, edit the list. Names that don't match any theme are skipped with a warning.

If the key is missing entirely, as in config files from earlier versions, the menu lists every name under `themes`, sorted. Writing the list yourself takes over from that.

#### `themes`

A map of your own named theme objects. Built-in themes don't belong here: refer to them by name in `theme`, `default-theme`, or `available-themes` instead. A `themes` entry with the same name as a built-in or installed theme is ignored with a warning, since those themes can't be redefined; to keep its colors, rename it. Each key is an arbitrary theme name; the value is an object whose fields set terminal colors and an optional background image. All fields are optional; omitting a color keeps the xterm.js default for that color. Every field can also be edited from the menu bar's **Themes → Edit Theme…** dialog, which saves back to this file.

Color values must be a 3- or 6-digit CSS hex color (e.g. `#fff` or `#14181d`) or a letters-only CSS named color (e.g. `red` or `cornflowerblue`). Invalid values are rejected at startup.

| Key | Description |
|-----|-------------|
| `foreground` | Default text color |
| `background` | Terminal background color |
| `cursor` | Cursor color |
| `cursor-accent` | Color of the character beneath the cursor |
| `selection-foreground` | Text color inside a selection |
| `selection-background` | Background color of a selection |
| `black` | ANSI color 0 |
| `bright-black` | ANSI color 8 (bright black / dark grey) |
| `red` | ANSI color 1 |
| `bright-red` | ANSI color 9 |
| `green` | ANSI color 2 |
| `bright-green` | ANSI color 10 |
| `yellow` | ANSI color 3 |
| `bright-yellow` | ANSI color 11 |
| `blue` | ANSI color 4 |
| `bright-blue` | ANSI color 12 |
| `magenta` | ANSI color 5 |
| `bright-magenta` | ANSI color 13 |
| `cyan` | ANSI color 6 |
| `bright-cyan` | ANSI color 14 |
| `white` | ANSI color 7 |
| `bright-white` | ANSI color 15 |
| `background-image` | Absolute path to a background image file on the server; a leading `~/` is expanded to your home directory. Must be a PNG, JPEG, GIF, or WebP image — both the file extension and the file's contents are checked. When set, the theme's background color is laid over the image as a tint (see `background-image-transparency`) so the image shows behind the terminal text. If the file is missing, isn't an absolute path, or isn't a supported image type, the server logs a warning and the theme is displayed as if no background image were set; the theme editor refuses to save such a path and shows the reason. |
| `background-image-transparency` | Integer from 0 to 100 (default `50`) setting how strongly the theme's background color tints the background image — the tint's opacity is the value divided by 100, so higher values make the image fainter: `0` shows the image untinted, `100` hides it behind the solid background color. Values outside 0–100 are rejected at startup. Has no effect without `background-image`. |

#### `profiles`

A map of named profile objects. Each key is an arbitrary profile name used in the `?profile=` query parameter. All fields are optional strings unless noted.

| Key | Type | Default | Description |
|-----|------|---------|-------------|
| `shell` | string | `$SHELL` | Path to the shell binary to launch (e.g. `/bin/fish`). Must not contain spaces. |
| `working-directory` | string | `$HOME` | The working directory for the shell. Supports `~` and `~/…` expansion. |
| `title` | string | `"b3tty"` | Browser tab title shown when this profile is active. |
| `commands` | list of strings | `[]` | Commands to run in the pseudo terminal immediately after it opens. Each entry is a shell command string. |
| `root` | string | `"/"` | The HTTP root path the server is mounted under. |

## Themes

b3tty allows the look and feel of the browser-based terminal to be customized in the b3tty config file. Themes set the colors used by the terminal representation in the browser. Multiple themes can be defined in the config file. One theme is active at startup (set by the `theme` key), and additional themes can be switched to at runtime using the **Themes** menu in the menu bar without reloading the page. Selecting the already-active theme from the menu is a no-op and does not make a network request.

Each color value in a theme must be either a 3- or 6-digit CSS hex color (e.g. `#fff` or `#14181d`) or a letters-only CSS named color (e.g. `red` or `cornflowerblue`). Invalid color values are reported at startup and the server will not start until they are corrected.

In addition to the standard terminal palette colors, themes support two cursor-specific keys:

| Key | Description |
|-----|-------------|
| `cursor` | Color of the terminal cursor |
| `cursor-accent` | Color of the character beneath the cursor |

## Profiles

Profiles are used to set the default terminal behavior when navigating to the b3tty url. Profiles allow the working directory and shell to be used to be set when the pseudo terminal is started by the server. The title of the browser tab can also be set to make different profiles easier to distinguish from one another.

Unlike server, terminal, and theme settings, different profiles can be used by different browser tabs (or browser windows) when connecting to the b3tty server. To use a profile defined in the b3tty config file, add the `profile=` query parameter to the end of the b3tty url where the value is the name of the profile to use. When more than one profile is configured, a **Profiles** menu also appears in the menu bar; selecting a profile from it opens that profile in a new browser tab.

When a non-default profile is active, the profile's name (its key in the config file) is displayed in a small label below the terminal in the browser. The label uses the configured font family, font size, and theme foreground and background colors. The label is hidden when using the default profile. A tab on a persistent session takes the label from the session's own profile, even though its URL doesn't name the profile.

When more than one profile is configured, the server lists them on startup with their URL, shell, and working directory:

```
2024/10/14 00:49:12 [INFO ] Configured profiles:
2024/10/14 00:49:12 [INFO ]   projects    http://localhost:8080/?token=2uzc8uFR7o5yUDy9&profile=projects    (shell: /bin/fish | dir: ~/projects)
2024/10/14 00:49:12 [INFO ]   work        http://localhost:8080/?token=2uzc8uFR7o5yUDy9&profile=work        (shell: /bin/zsh  | dir: ~/work)
```

Profile names are sorted alphabetically and aligned for readability.

## Sessions

Every tab runs its shell in a session, and a session is one of two kinds:

- **Quick** — the session belongs to its tab: closing or reloading the tab ends it, and so does stopping the server. This is how b3tty worked before persistent sessions.
- **Persistent** — the session keeps running after its tab closes, and after the server stops or restarts, until its shell exits or you end it. Any tab can attach to it later and pick up where it left off.

A tab whose URL names no session, such as the one `b3tty start` opens, opens what `default-session` says (see [`terminal`](#terminal)):

- `auto` (the default) re-attaches to the persistent session that a tab most recently detached from, whether that tab, the browser or the server closed, so opening b3tty again picks up where you left off. It only picks a session no tab is attached to, never taking one over; with none free, it starts a new persistent session. The URL's profile is ignored when it re-attaches.
- `new` always starts a new persistent session.
- `quick` starts a quick session.

Tabs restored from the browser's history name their sessions in their URLs, so they re-attach to the same sessions whatever `default-session` says. A quick session's shell runs under the b3tty server itself. A persistent session's shell runs under its own small b3tty process (a *session host*), which is what lets it outlive the server. Sessions don't survive logging out or rebooting the machine.

### Starting sessions

The menu bar's **Session** menu and the command palette's **Sessions** group start sessions in a new browser tab, leaving the current tab and its session as they are:

- **New Persistent Session** (`new:persistent-session`) starts a persistent session at the current tab's size and with its profile.
- **New Quick Session** (`new:quick-session`) opens a quick session, whatever `default-session` says. A URL with `?mode=quick` does the same.
- **Attach to Session…** (`attach:session`) opens the session manager.

If the browser blocks the new tab, a dialog asks you to allow pop-ups for b3tty; if the server can't be reached or refuses, the new tab closes and a dialog says why.

### Session manager

The session manager lists every running session: its nickname (or its id when it has none), id, mode, size, when it started, and its state (attached, detached, not responding, or older version). The session this tab is on is outlined and marked "this tab". The list updates live while the manager is open.

- **Attach** opens the session in a new browser tab and never replaces the current one. Attaching to a session that another tab has open takes it over, so the manager asks first; the other tab is told and offers **Re-attach**, which takes the session back. Quick sessions belong to the tab that opened them, and sessions that aren't responding or were started by an older b3tty can't be attached, so they have no **Attach**.
- **End** asks first, then kills the session and every program in it. Any session can be ended.

### Re-attaching and reconnecting

A tab on a persistent session keeps the session in its URL, so reloading it or opening a bookmark of it later attaches to the same shell. On attaching, the tab redraws the session's recent output (up to the last 1 MB) and full-screen programs such as editors redraw themselves.

If a persistent tab's connection drops, for example because the server restarted, it reconnects on its own, showing a small "Reconnecting…" badge. After 10 attempts, about a minute and a half, it gives up and offers **Retry**. If the server answers but the session has ended, or the link isn't valid, the tab says so and stops trying, as does a tab of an ended session reopened from the browser's history or a bookmark. A tab that reconnects never takes the session back from another tab that attached to it meanwhile: it says the session was taken over and offers **Re-attach**. While a tab can't reach its session (taken over, reconnecting, or given up), the terminal hides its cursor and ignores the keyboard.

When a quick session's shell exits, or its connection closes, a dialog says so; a quick tab never reconnects.

### Session URLs and tokens

A persistent tab's URL has the form `?session=<id>&token=<session token>`. The session token is the session's own: it opens only that session, stays the same across server restarts (unlike the token the server prints at startup, which is new every time), and stops working when the session ends. A tab opened with the server's token, as **Attach** does, swaps it for the session's own token when it attaches. Anyone with a session URL can use that session, and through it b3tty as you, so keep it as private as the server's URL.

### Sessions from the command line

`b3tty session list` prints the running sessions as a table: id, nickname, mode, state (worded as in the session manager), size, when each started, and whether a tab is attached. `--json` prints the same list as JSON, in the session API's format.

`b3tty session kill <id-or-nickname>` ends a session and prints how it ended, for example `session 1a2b3c4d "work" ended (killed by a signal)`, or `(exit code N)` when its shell exited by itself first. It exits non-zero for a name that matches no session.

Both work whether or not a server is running:

- **Server running** — they ask it, using the port and token in its lock file, so the results are the ones the session manager shows.
- **No server running** — they talk to each session's host themselves. `list` shows the hosts a server would find and changes nothing. `kill` asks a host that answers to end its session, and reports its exit code. A host that doesn't answer, or that an older b3tty started, gets SIGTERM, then SIGKILL two seconds later, and its exit code can't be known. A session whose host has already gone only has its files removed. A pid is signalled only after b3tty checks it is still that session's host, so a pid that another program has reused is never touched. A host that isn't responding can't tell anyone its nickname, so it can only be named by its id.

Sessions are never cleaned up behind your back: a persistent session runs until its shell exits or you end it.

### Where session files live

Each persistent session has a registry file, `~/.config/b3tty/sessions/<id>.json`, and a socket its host listens on, `<id>.sock` in the same directory (or in a private directory under `$XDG_RUNTIME_DIR` or `$TMPDIR` when that path would be too long for a socket). The directory and files are readable only by your user, since a persistent session's registry file holds its token. The server and `b3tty session` keep this directory up to date: a session's files are removed when it ends, and leftovers are cleaned up when the server starts.

## Menu bar

The menu bar is a browser-side control strip that appears at the top of the terminal page when at least one theme or one non-default profile is configured. It is always present in the DOM but completely hidden when there is nothing to show.

**Appearance and interaction:**
- When collapsed, only a thin trigger strip is visible at the top of the viewport.
- Hovering over the trigger slides the full menu bar into view.
- The menu bar automatically hides after 5 seconds of inactivity, or immediately when you click outside it.
- When the menu bar opens or closes, the terminal resizes to fill the available space.

**Session menu** — **New Persistent Session**, **New Quick Session**, and **Attach to Session…** (see [Sessions](#sessions)).

**Themes menu** — The first item is always **Select Theme…**, which opens the Theme Selector overlay (see below). When `available-themes` lists any themes, a separator is shown followed by one item per theme, in list order; selecting a theme applies it immediately without reloading the page.

**Profiles menu** — visible when more than one profile is configured. Selecting a profile opens that profile in a new browser tab.

**Colors** — the menu bar uses the terminal's foreground color as its background and the terminal's background color as its text color, so it contrasts naturally with the active theme. When the theme is changed via the Themes menu, the menu bar colors update automatically to match.

## Command palette

Press **Ctrl+Shift+;** in the terminal to open the command palette, a keyboard-driven search box for everything the menu bar can do. Type to filter, use **↑**/**↓** to choose, **Enter** to run, and **Esc** (or click outside the palette) to close and return to the terminal.

Each command's label starts with its kind, so commands that open a dialog are easy to tell apart from ones that act right away:
- `select:theme`, `edit:theme`, `edit:profile`, `b3tty:settings`, and `b3tty:about` open the same dialogs as the menu bar
- `export:theme` exports the active theme as a `.b3theme` package (see [Sharing themes](#sharing-themes)), and `import:theme` opens the theme import dialog
- `copy:theme` and `delete:theme` open the Theme Editor on the active theme and go straight to its **Copy…** or **Delete…** (see [Theme Editor](#theme-editor))
- `theme:<name>` (for example `theme:b3tty-light`), one per theme in the Themes menu, switches to that theme
- `profile:<name>`, one per non-default profile, opens that profile in a new browser tab
- `new:persistent-session`, `new:quick-session`, and `attach:session`, in the **Sessions** group, do what the Session menu's items do (see [Sessions](#sessions))

Themes and profiles added while the page is open appear in the palette right away. With an empty search, recently run commands are listed first; recents are remembered in the browser across page reloads.

The command palette works even when the menu bar is disabled (`--show-menubar disable`, or `show-menubar: disable` in the `server` section of the config file).

## Theme Selector

The Theme Selector is a full-page overlay that lets you browse and apply any built-in, installed, or user-defined theme from directly inside the terminal page, without editing the config file.

### Opening the Theme Selector

Click **Select Theme…** at the top of the Themes menu in the menu bar. The overlay opens in front of the terminal — the PTY session continues running in the background and is never interrupted.

### Browsing themes

The overlay displays a card for each available theme, grouped as **Your themes**, **Installed**, and **Built-in** (a group with no themes is left out). Each card shows the theme name and a row of color swatches drawn from the theme's palette, so you can preview the color scheme before applying it. An installed theme's card also shows its author and version, its name links to the theme's repository, and a **Modified** badge appears when its package has changed since it was installed.

Click a card to select it. The **OK** button becomes active once a card is selected.

### Applying a theme

Click **OK** to apply the selected theme. The following happens immediately, without a page reload:

1. The theme colors are applied to the terminal and the page background.
2. The `theme` key in your config file is updated, and the theme is added to `available-themes` if it isn't there already, so the selection persists across restarts and the theme appears in the Themes menu. Built-in and installed themes are referenced by name; their colors are never copied into your config file.

Click **Cancel** at any time to close the overlay without making any changes.

### Built-in themes

b3tty ships with two built-in themes, both available in the Theme Selector without any config file changes:

| Theme | Style |
|---|---|
| b3tty-dark | Dark (default dark theme) |
| b3tty-light | Light (default light theme) |

Before 1.14.0, b3tty also had Catppuccin Mocha, Catppuccin Latte, Dracula, Tokyo Night, Solarized Dark, Solarized Light, One Light, and Gruvbox Light built in. They are now `.b3theme` packages you can install like any other theme (see [Installing themes](#installing-themes)). If your config still names one of them in `theme`, `default-theme`, or `available-themes` and you don't install it, b3tty warns about the unknown name and falls back as it would for any missing theme. The packages are made by `scripts/export-legacy-themes.sh`.

Installed themes and user-defined themes from the `themes` section of the config file also appear in the Theme Selector alongside the built-in ones.

## Theme Editor

**Themes → Edit Theme…** (or `edit:theme` in the command palette) opens the Theme Editor. Its left panel starts with **Create new theme** and **Import theme…**, then lists every theme grouped as **Your themes**, **Installed**, and **Built-in**.

- **Your themes** can be edited: select one, change its colors or background image, and click **Save** to save and apply it. The editor stays open so you can keep editing; **Reset** throws away your unsaved changes to the selected theme, putting back its saved values; **Close** closes the editor. Its **Export…** button saves it as a `.b3theme` package (see [Sharing themes](#sharing-themes)).
- **Unsaved changes** are kept while you look at other themes: a theme you've changed but not saved, including a new theme in progress, shows an **Unsaved** badge on its card, and selecting it again brings your changes back. They last until the editor is closed or the page is reloaded; **Close** asks before discarding them.
- **Installed and built-in themes** are shown read-only, with every field disabled and a note saying to copy the theme to make your own.
- **Copy…** at the bottom of the left panel copies the selected theme, of any kind, into a new theme of your own, asking for its name (`<name>-copy` by default). The copy is selected right away so you can edit it. An installed theme's background image is saved to `~/.config/b3tty/backgrounds/` for the copy.
- **Delete…** asks for confirmation, then deletes one of your themes, uninstalls an installed one, or removes a built-in theme from the Themes menu (it stays in the Theme Selector). It's unavailable for a built-in theme that isn't in the menu. None of this can be undone. If you delete the active theme, b3tty switches to `default-theme`, or to no theme.
- **Import theme…** installs a `.b3theme` package from a path on the server (see [Installing themes](#installing-themes)); the new theme is then selected under **Installed**.

## Profile Editor

**Profiles → Edit Profile…** (or `edit:profile` in the command palette) opens the Profile Editor, which works like the Theme Editor. Its left panel starts with **Create new profile**, then lists your profiles (every profile except `default`, which can't be edited here).

- Select a profile, change its shell, title, working directory, root, or startup commands, and click **Save** to save it to the config file. Saving doesn't switch the current tab to the profile; open it from the **Profiles** menu. The editor stays open; **Reset** puts back the saved values, and **Close** closes the editor. A profile's name can't be changed once it's saved; copy it instead.
- **Unsaved changes** are kept while you look at other profiles, with an **Unsaved** badge on the card, until the editor is closed or the page is reloaded; **Close** asks before discarding them.
- **Copy…** saves a copy of the selected profile under a new name (`<name>-copy` by default) and selects it. Unsaved changes aren't copied.
- **Delete…** asks for confirmation, then deletes the selected profile. This can't be undone.

## Sharing themes

A user-defined theme can be exported as a `.b3theme` package to share with other b3tty users. The package holds only that theme. None of your settings, profiles, or other themes are included.

There are three ways to export:
- **Theme editor:** select a saved theme and click **Export…** next to its name.
- **Command palette:** run `export:theme` to export the active theme.
- **CLI:** run `b3tty theme export <name> --output <path>` (or `-o <path>`). It reads the config file directly, so the server doesn't need to be running.

Each path asks for a file path. It can be absolute or start with `~` for your home directory, and `.b3theme` is added if it's missing. The directory must already exist, since it is never created, and an existing file is never overwritten. The theme editor and command palette write the file on the machine running the b3tty server. Only user-defined themes can be exported: everyone already has the built-in ones, and an installed theme belongs to its author. To share your own version of an installed theme, copy it first (see [Installing themes](#installing-themes)). The export contains the saved version of the theme, so unsaved changes in the theme editor are left out.

Every package also records four details about the theme, all required:

- **Repository:** an `https://` URL of the theme's source repository.
- **Author.**
- **Theme version:** free-form, so `1.2.0` and `2024-spring` both work. It's the theme's own version and has nothing to do with the b3tty version.
- **Description.**

b3tty saves these details with the theme in `conf.yaml` after a successful export, along with a package ID it generates the first time. The next export fills them in for you and reuses the ID, so people who installed an earlier version of the theme will see the new package as an upgrade of it. Bump the theme version when you publish changes; the export dialog and the CLI warn when it matches the last export.

On the CLI, pass the details with `--repo`, `--author`, `--description`, and `--theme-version`. All four are needed on a theme's first export. After that, any flag you leave out uses the saved value:

```bash
b3tty theme export midnight -o ~/midnight --repo https://github.com/jane/midnight --author "Jane Doe" --theme-version 1.2.0 --description "Deep navy with pastel accents"
b3tty theme export midnight -o ~/midnight-1.3 --theme-version 1.3.0
```

The saved details live in a `package:` block under the theme in `conf.yaml`. Editing the theme's colors keeps them, but if the block is lost, the next export gets a new ID and is treated as a separate theme rather than an upgrade.

A `.b3theme` file is a zip archive with this layout:

```
manifest.json
theme.json
assets/background.<ext>   (only when the theme has a background image)
```

- `manifest.json` holds `schemaVersion` (currently `1`), `kind` (always `theme`), the theme's `id` and `name`, its `repo`, `author`, `description`, and `themeVersion`, the `b3ttyVersion` that made it, `createdAt` (UTC, RFC 3339), and `files`, which gives the in-package paths of `themeFile` and, if there is one, `backgroundImage`.
- `theme.json` holds the theme's colors and `backgroundImageTransparency`, in the same JSON shape b3tty's built-in themes use. The background image's path on your machine is not included.
- If the theme's background image is missing or isn't a supported image, the export fails, and the error explains why. So does an image too large for the package to stay within the 20 MB import limit.

## Installing themes

A `.b3theme` package someone shared can be installed from the Theme Editor's **Import theme…** (or `import:theme` in the command palette) by entering its path on the machine running b3tty, or with the CLI:

```bash
b3tty theme import ~/Downloads/midnight.b3theme
b3tty theme set midnight
```

Either way the theme is installed and added to the end of the Themes menu, but not applied; pick it from the Themes menu or the Theme Selector, or run `b3tty theme set`, to use it.

Installed themes appear in the Theme Selector, and can be removed from or re-added to the Themes menu like any other theme, but they can't be edited or exported: an installed theme stays exactly as its author published it. To change one, copy it into a theme of your own with the Theme Editor's **Copy…** or the CLI, then edit and export the copy (it gets its own package ID, so it's never mistaken for the original):

```bash
b3tty theme copy midnight my-midnight
```

An installed theme's background image lives inside its package, so copying the theme saves the image to `~/.config/b3tty/backgrounds/` and points the copy at that file.

When b3tty is running, the CLI's `import`, `copy`, and `delete` update it right away, including any open browser tabs; otherwise the change is picked up the next time it starts.

### Packages are checked before they're installed

A package is installed only if it is a valid `.b3theme` file of at most 20 MB (also counting its contents uncompressed), holding nothing but a manifest, the theme, and at most one background image (PNG, JPEG, GIF, or WebP). Every color must be valid, the manifest must name an author, version, description, and an `https://` repository, and the package must have been made by a b3tty that writes the `kind` field (re-export older packages). The theme's name can't match any other theme's, whether built-in, installed, or one of your own; rename your own theme first if it clashes.

### Upgrades

Importing a package with the same package ID as an installed theme replaces it with the new version, keeping its place in the Themes menu (or its absence, if you took it out), and keeping it active if it was. Since anyone can copy a package ID, b3tty asks before replacing, and says so when the new version has a different author or repository than the installed one: the import dialog shows the details and turns **Import** into **Replace**, and the CLI asks unless you pass `--yes`. An upgrade can't rename a theme: a package with an installed theme's ID but a different name is rejected. Importing the exact package that's already installed does nothing.

### Deleting

The Theme Editor's **Delete…** and `b3tty theme delete <name>` ask for confirmation (skip it in the CLI with `--yes`), then:
- deletes one of your own themes from the config file,
- uninstalls an installed theme, which can't be undone without the package file, or
- removes a built-in theme from the Themes menu; it stays available in the Theme Selector.

If you delete the active theme, b3tty switches to `default-theme`, or to no theme.

### Where installed themes live

Installed packages are kept unchanged in `~/.config/b3tty/plugins/`, one directory per package named after its SHA-256 digest, with `installed.json` listing what's installed. b3tty owns this directory. Background images stay inside their packages and are read only when they're displayed, so installed themes cost almost no memory. Every time the server starts or reloads its themes, it re-checks each package against its digest: a package that changed still loads, but b3tty warns about it, and `b3tty theme list` marks it `(modified)`. Other `b3tty` commands skip this check, so they stay fast however large the installed themes are. To check all packages yourself, and to find leftover directories no installed theme uses, run:

```bash
b3tty theme verify   # exits with status 1 when anything is wrong
b3tty theme gc       # removes the leftover directories
```

`b3tty theme list` shows every theme grouped as your themes, installed, and built-in, with each installed theme's author, version, and repository. `*` marks the active theme and `+` the themes in the Themes menu.

## Debug mode

Passing `--debug` to `b3tty start` enables verbose diagnostic output:

```bash
b3tty start --debug
```

On the server side, additional `[DEBUG]` log lines are printed covering startup configuration, incoming request metadata, PTY dimensions, resize events, and WebSocket lifecycle events.

On the browser side, debug mode activates keypress round-trip timing. After each keypress, the time from when the input is sent to the server until xterm.js has finished rendering the PTY response is printed to the browser console:

```
[b3tty] keypress round-trip: 4.23ms
```

Debug mode has no effect on normal terminal operation and is intended for development and performance investigation only.

## Architecture

b3tty uses a client/server model to enable the connection from a web browser to a pseudo terminal. When the server is started, a url where b3tty can be accessed from a web browser is displayed. When the url is visited through a web browser, the server renders an HTML page containing a JSON configuration object (`window.B3TTY`) with the terminal settings, then loads the frontend JavaScript bundle. The frontend determines the width of the browser window to know how many columns to use, then opens a WebSocket connection with that size. For a quick session, the server starts a new pseudo terminal sized to those dimensions itself; for a persistent one, it starts a session host, a copy of b3tty that owns the pseudo terminal, and relays between it and the WebSocket over a Unix socket (see [Sessions](#sessions)). All keyboard input is forwarded over the WebSocket to the pseudo terminal, and any output from the pseudo terminal is sent back and displayed on the page.

When the shell exits, `[exited]` is written to the terminal, the cursor is hidden, and a dialog shows the shell's exit code (or that it was killed by a signal). When the WebSocket connection closes unexpectedly without an exit (e.g. a network drop), a dialog says the connection has been closed instead.

### A word on security

Because b3tty is opening a connection from a web browser to a new psuedo terminal proccess as the user of b3tty's parent process, it's important to ensure the connection and access to the server are secure. For this reason, b3tty features several security features.

#### Origin check

The server will only allow connections from localhost or 127.0.0.1 as part of an origin check. This is to prevent opening a remote connection to a b3tty server. If access to remote machine is needed, run betty locally then SSH into the remove machine from b3tty.

#### Access token

By default, when the server starts, the url with a token of 24 randomly generated characters is provided and must be provided to access the b3tty client in the browser. This is to prevent a user without access to the terminal session where b3tty was started from guessing the url. This behavior can be disabled by passing the `--no-auth` flag at start up or setting the `server.no-auth: true` property in the b3tty config.

The token is required on every request except the static client files: the page itself, the WebSocket connection that carries the terminal session (`/ws`), the background image (`/background`), and every API endpoint the browser client and the `b3tty settings` / `b3tty theme` / `b3tty session` commands use to change settings, themes, profiles, and sessions. A persistent session's URL carries that session's own token instead, which opens only that session (see [Session URLs and tokens](#session-urls-and-tokens)). The browser client and the CLI pass it along automatically (the CLI reads it from the running server's lock file, `~/.config/b3tty/b3tty.lock`, which only your user can read). Without it, any program able to reach the port could open a shell, or quietly change what a profile runs or turn authentication off.

Each failed token validation on the page itself incurs an exponential backoff delay before the 403 response is sent: 1s after the first failure, doubling on each subsequent attempt up to a maximum of 30s. The counter resets when a valid token is presented. Backoff is skipped entirely when `--no-auth` is set.

#### Content Security Policy

The server sets a `Content-Security-Policy` header on every page response. Scripts are restricted to same-origin files and a single per-request nonce used for the inline configuration block. `'wasm-unsafe-eval'` is also permitted to support xterm.js's internal use of WebAssembly. Framing by other pages is blocked via `frame-ancestors 'none'`.

#### CSRF protection

Every API request that changes something (settings, themes, profiles, sessions) is protected against cross-site request forgery. Requests that carry a `Sec-Fetch-Site` header with a value other than `same-origin` are rejected. This header is set automatically by browsers and cannot be overridden by page scripts.

#### TLS

The connection between the client and server can be secured over TLS. Using TLS will change the protocol from http and ws to https and wss as well as change the default port from 8080 to 8443. TLS can be enabled by passing the `--tls`, `--cert-file`, and `--key-file` flags on start up or by setting the `server.tls: true`, `server.cert-file: <file path>`, and `server.key-file: <file path>` properties in the b3tty config.

## Contributing

Pull requests are welcome. The following checks run automatically on every PR and must pass before merging:

- **Test** — `make test` runs the full Go and bun test suites.
- **Format** — `make format-check` verifies that all frontend TypeScript source files are formatted with prettier. Run `make format` locally to fix any formatting issues before pushing.

The component styles also live in a b3tty design system artifact used for reviewing and tweaking them. After changing `src/client/components/` or `src/client/design.ts`, run `make design-system` to rebuild the artifact's component bundle at `build/design-system/bundle.js`.

When a PR that updates the `VERSION` file is merged into `main`, a git tag matching the new version number is created automatically.
