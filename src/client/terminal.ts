import { Terminal } from "@xterm/xterm";
import type { ITerminalInitOnlyOptions, ITerminalOptions, ITheme } from "@xterm/xterm";
import { FitAddon } from "@xterm/addon-fit";
import type { WebLinksAddon } from "@xterm/addon-web-links";
import type { ImageAddon } from "@xterm/addon-image";
import type {
    TermConfig,
    ThemeActivateResponse,
    EditProfileResponse,
    BellElementLike,
    SocketLike,
    SocketMessageEvent,
    TerminalLike,
    ClientConfig,
    ThemeConfig,
    SettingsConfig,
    TerminalClient,
    PaletteCommand,
    ThemeLists,
    SessionControl,
    SessionInfo,
    CreateSessionRequest,
} from "./types.ts";
import { DEFAULT_BACKGROUND_IMAGE_TRANSPARENCY, isSessionControl, isSessionsBroadcast } from "./types.ts";
import { isValidWsProtocol, isValidPort, isValidUri } from "./validators.ts";
import {
    postThemeConfig,
    postAddTheme,
    getSettings,
    getSessions,
    setApiToken,
    apiToken,
    postCreateSession,
} from "./api.ts";
import {
    acceptsInput,
    connectionReducer,
    connectionView,
    connectionDialogStep,
    initialConnectionState,
    nudgedSize,
    parseSessionParams,
    isReconnect,
    reconnectDelay,
    replayStartsInAltScreen,
    sessionSearch,
    sessionTitle,
    type ConnectionAction,
    type ConnectionState,
} from "./connection-state.ts";
import { ShadeSwapper } from "./shade-swap.ts";
import type {
    AttachSessionDetail,
    B3ttyDialog,
    B3ttyMenuBar,
    B3ttySessionBadge,
    B3ttySessionManager,
    B3ttyThemePicker,
    MenuBarColors,
    ThemeExportRequest,
    ThemeImportRequest,
    ThemeImportedDetail,
} from "./components/index.ts";

export const THEME_KEYS = [
    "foreground",
    "background",
    "cursor",
    "cursorAccent",
    "black",
    "brightBlack",
    "red",
    "brightRed",
    "green",
    "brightGreen",
    "yellow",
    "brightYellow",
    "blue",
    "brightBlue",
    "magenta",
    "brightMagenta",
    "cyan",
    "brightCyan",
    "white",
    "brightWhite",
    "selectionForeground",
    "selectionBackground",
] as const;

/**
 * Returns the WebSocket and HTTP protocol strings based on whether TLS is enabled.
 */
export function getProtocols(tls: boolean): { wsProtocol: string; httpProto: string } {
    return {
        wsProtocol: tls ? "wss" : "ws",
        httpProto: tls ? "https" : "http",
    };
}

/**
 * Converts a CSS hex color (#rgb or #rrggbb) to an rgba() string with the given alpha.
 * Falls back to rgba(0, 0, 0, alpha) for any input that is not a valid hex color.
 */
export function hexToRgba(hex: string, alpha: number): string {
    const full = hex.replace(/^#([0-9a-fA-F])([0-9a-fA-F])([0-9a-fA-F])$/, "#$1$1$2$2$3$3");
    const m = full.match(/^#([0-9a-fA-F]{2})([0-9a-fA-F]{2})([0-9a-fA-F]{2})$/);
    if (!m) return `rgba(0, 0, 0, ${alpha})`;
    return `rgba(${parseInt(m[1]!, 16)}, ${parseInt(m[2]!, 16)}, ${parseInt(m[3]!, 16)}, ${alpha})`;
}

/**
 * Returns a semi-transparent version of color at the given alpha (0–1).
 * Hex colors (#rgb / #rrggbb) are converted to rgba(); named CSS colors fall
 * back to rgba(0, 0, 0, alpha) since their RGB values are not known at runtime.
 */
export function withAlpha(color: string, alpha: number): string {
    if (color.startsWith("#")) return hexToRgba(color, alpha);
    return `rgba(0, 0, 0, ${alpha})`;
}

/**
 * Returns the color value, falling back to "white" if undefined or empty.
 */
export function setLight(color: string | undefined): string {
    return color || "white";
}

/**
 * Returns the color value, falling back to "black" if undefined or empty.
 */
export function setDark(color: string | undefined): string {
    return color || "black";
}

/**
 * Derives the menu bar's background/foreground colors from a theme's foreground
 * and background colors, falling back to white/black when unset.
 */
export function menuBarColors(theme: { foreground?: string; background?: string }): MenuBarColors {
    return { bg: setLight(theme.foreground), fg: setDark(theme.background) };
}

/**
 * Derives the menu bar's hover-vs-visible rendering mode from config.showMenubar.
 * Anything other than "visible" (including undefined/"hover") falls back to "hover".
 */
export function menuBarMode(config: Pick<TermConfig, "showMenubar">): "hover" | "visible" {
    return config.showMenubar === "visible" ? "visible" : "hover";
}

/**
 * Extracts defined theme color values from the config's theme object.
 * Only keys present in THEME_KEYS with truthy values are included.
 */
export function buildTheme(themeConfig: ThemeConfig | ThemeActivateResponse): ITheme {
    const theme: Record<string, string> = {};
    for (const k of THEME_KEYS) {
        const val = themeConfig[k];
        if (val) theme[k] = val;
    }
    return theme as ITheme;
}

/**
 * Fallback font stack appended after the user's configured font family.
 */
export const FONT_FALLBACK_STACK = "Menlo, DejaVu Sans Mono, Ubuntu Mono, Inconsolata, Fira, monospace";

/**
 * The `font-feature-settings` value for the terminal's rows, set as the
 * `--b3tty-font-features` custom property that terminal.css applies to
 * `.xterm-rows`. Ligatures are asked for explicitly because xterm's DOM renderer
 * gives each row a tiny non-zero letter-spacing (to correct cell widths for
 * rounding), and browsers turn optional ligatures off whenever letter-spacing
 * isn't zero. Turning them off is explicit too, so a row whose spacing happens to
 * be exactly zero doesn't show them anyway. A font without ligatures is
 * unaffected either way.
 */
export function ligatureFeatures(enabled: boolean): string {
    return enabled ? `"liga" 1, "calt" 1` : `"liga" 0, "calt" 0`;
}

/**
 * Builds the font-family value for xterm.js, appending FONT_FALLBACK_STACK after
 * the configured font family (or using it alone when fontFamily is empty).
 */
export function buildFontFamily(fontFamily?: string): string {
    return fontFamily ? `${fontFamily}, ${FONT_FALLBACK_STACK}` : FONT_FALLBACK_STACK;
}

/**
 * Builds the value for the --b3tty-font-family CSS custom property, quoting the
 * configured font family and falling back to "monospace" when empty.
 */
export function buildFontFamilyCssVar(fontFamily?: string): string {
    return fontFamily ? `"${fontFamily}", monospace` : "monospace";
}

/**
 * Builds the xterm.js Terminal options object from the b3tty config and resolved theme.
 * Pass allowTransparency=true when a background image is active so xterm.js renders
 * its canvas with a transparent background, letting the page background show through.
 */
export function buildTermOptions(
    config: ClientConfig,
    theme: ITheme,
    allowTransparency = false
): ITerminalOptions & ITerminalInitOnlyOptions {
    const options: ITerminalOptions & ITerminalInitOnlyOptions = {
        cursorBlink: false,
        fontFamily: buildFontFamily(config.fontFamily),
        fontSize: config.fontSize,
    };
    if (allowTransparency) options.allowTransparency = true;
    options.rows = config.rows;
    options.cols = config.columns;
    if (Object.keys(theme).length > 0) options.theme = theme;
    return options;
}

/**
 * Builds the URL used to open the terminal WebSocket connection. cols/rows are
 * carried as query parameters so the server can size the pty at upgrade time
 * without a separate /size round trip before the socket opens. The server
 * requires the page's auth token on /ws, so it is carried over from the page's
 * own query string (`search`) when present (it is absent in no-auth mode): the
 * run token, or for a persistent tab its session's own token. session, when given,
 * attaches to that persistent session instead of starting a quick one. Without it,
 * the page's mode (mode=quick, from New Quick Session) is carried over too, so the
 * tab opens a quick session whatever the default-session setting says. reconnect
 * marks an attach the tab retries on its own, which must not take the session over;
 * its client is the tab's dropped connection, if it ever attached.
 */
export function buildWsUrl(
    wsProtocol: string,
    uri: string,
    port: number,
    cols: number,
    rows: number,
    search = "",
    session?: string,
    reconnect?: { client?: string }
): URL {
    if (!isValidWsProtocol(wsProtocol)) throw new Error(`Invalid WebSocket protocol: "${wsProtocol}"`);
    if (!isValidUri(uri)) throw new Error(`Invalid URI: "${uri}"`);
    if (!isValidPort(port)) throw new Error(`Invalid port: ${port}`);
    const url = new URL(`${wsProtocol}://${uri}:${port}/ws`);
    url.searchParams.set("cols", String(cols));
    url.searchParams.set("rows", String(rows));
    const params = new URLSearchParams(search);
    const token = params.get("token");
    if (token) url.searchParams.set("token", token);
    const mode = params.get("mode");
    if (session) url.searchParams.set("session", session);
    else if (mode) url.searchParams.set("mode", mode);
    if (session && reconnect) {
        url.searchParams.set("reconnect", "1");
        if (reconnect.client) url.searchParams.set("client", reconnect.client);
    }
    return url;
}

/**
 * Handles an incoming WebSocket message by writing its content to the terminal.
 * ArrayBuffer messages are decoded as streaming UTF-8; string messages are written directly.
 * writeCallback, when provided, is passed to term.write and fires after xterm.js has
 * fully parsed and rendered the data — used by debug timing to mark the end of a round-trip.
 * Text messages are JSON control messages, dispatched by type to onSettings, onTheme
 * (whose name is "" when the server switched to no theme), onThemes, onSession (the
 * tab's own session: attached, taken-over, unavailable, exited, disconnected) and onSessions (the
 * session list broadcast).
 */
export function handleSocketMessage(
    event: SocketMessageEvent,
    decoder: TextDecoder,
    term: TerminalLike,
    writeCallback?: () => void,
    onSettings?: (t: TerminalClient) => void,
    onTheme?: (name: string, theme: ThemeActivateResponse) => void,
    onThemes?: (lists: ThemeLists) => void,
    onSession?: (msg: SessionControl) => void,
    onSessions?: (sessions: SessionInfo[]) => void
): void {
    if (!(event.data instanceof ArrayBuffer)) {
        if (typeof event.data === "string" && event.data.length > 0) {
            try {
                const parsed: unknown = JSON.parse(event.data);
                if (isSessionControl(parsed)) {
                    onSession?.(parsed);
                    return;
                }
                if (isSessionsBroadcast(parsed)) {
                    onSessions?.(parsed.sessions);
                    return;
                }
                const msg = parsed as {
                    type: string;
                    terminal?: TerminalClient;
                    name?: string;
                    theme?: ThemeActivateResponse;
                } & Partial<ThemeLists>;
                if (typeof msg !== "object" || msg === null) return;
                if (msg.type === "settings" && msg.terminal && onSettings) {
                    onSettings(msg.terminal);
                } else if (msg.type === "theme" && typeof msg.name === "string" && msg.theme && onTheme) {
                    onTheme(msg.name, msg.theme);
                } else if (
                    msg.type === "themes" &&
                    Array.isArray(msg.themeNames) &&
                    Array.isArray(msg.themes) &&
                    onThemes
                ) {
                    onThemes({ themeNames: msg.themeNames, themes: msg.themes });
                }
            } catch {}
        }
        return;
    }
    const data = decoder.decode(event.data, { stream: true });
    if (writeCallback !== undefined) {
        term.write(data, writeCallback);
    } else {
        term.write(data);
    }
}

/** Returns the 32-bit FNV-1a hash of s as a hex string. */
function fnv1a(s: string): string {
    let h = 0x811c9dc5;
    for (let i = 0; i < s.length; i++) {
        h ^= s.charCodeAt(i);
        h = Math.imul(h, 0x01000193);
    }
    return (h >>> 0).toString(16);
}

/**
 * Returns the URL of a theme's background image. The server requires the page's
 * auth token on /background, so it is carried over from the page's own query string
 * (`search`) when present. Browsers reuse an image the page already loaded for the
 * same URL without making a request, so the URL must change whenever the image does:
 * the theme name gives each theme its own URL, and `v` (a hash of imagePath, which the
 * server ignores) changes it when a theme's image path is edited. An empty themeName
 * omits the parameter, and the server falls back to the active theme.
 */
export function backgroundImageUrl(search: string, themeName: string, imagePath = ""): string {
    const params = new URLSearchParams();
    const token = new URLSearchParams(search).get("token");
    if (token) params.set("token", token);
    if (themeName) params.set("theme", themeName);
    if (imagePath) params.set("v", fnv1a(imagePath));
    const query = params.toString();
    return query ? `/background?${query}` : "/background";
}

/**
 * backgroundImageUrl for the current page. window is absent under bun test, which
 * has no DOM, so that case falls back to the token-less URL.
 */
function pageBackgroundImageUrl(themeName: string, imagePath = ""): string {
    return backgroundImageUrl(
        typeof window !== "undefined" ? (window.location?.search ?? "") : "",
        themeName,
        imagePath
    );
}

/**
 * Returns the alpha of the theme-background tint over a theme's background image:
 * its backgroundImageTransparency (0–100, default DEFAULT_BACKGROUND_IMAGE_TRANSPARENCY)
 * divided by 100, so higher transparency means a fainter image.
 */
export function backgroundImageAlpha(theme: { backgroundImageTransparency?: number }): number {
    return (theme.backgroundImageTransparency ?? DEFAULT_BACKGROUND_IMAGE_TRANSPARENCY) / 100;
}

/**
 * Resolves true when the image at url loads and false when it fails, which includes
 * any non-200 response from /background (the browser reports those as a load error).
 * Also resolves false where Image is unavailable (bun test has no DOM). Never rejects.
 */
export function loadBackgroundImage(url: string): Promise<boolean> {
    if (typeof Image === "undefined") return Promise.resolve(false);
    return new Promise((resolve) => {
        const img = new Image();
        img.onload = () => resolve(true);
        img.onerror = () => resolve(false);
        img.src = url;
    });
}

/**
 * Sets the xterm.js theme and page styles for a theme, with or without its
 * background image. With the image, xterm.js cell backgrounds are made fully
 * transparent, since the body-level tint over the image is the only color layer.
 */
function renderTheme(
    theme: ThemeConfig | ThemeActivateResponse,
    term: Terminal,
    hasBackgroundImage: boolean,
    themeName: string
): void {
    const builtTheme = buildTheme(theme);
    if (hasBackgroundImage) {
        builtTheme.background = withAlpha(theme.background || "#000", 0);
    }
    term.options.theme = builtTheme;
    applyThemeStyles(theme, hasBackgroundImage, themeName);
}

// backgroundRequestId identifies the most recent applyThemeWithBackground call, so a
// slow image load for a theme that has since been replaced can't apply its image
// over the newer theme.
let backgroundRequestId = 0;

/**
 * Applies a theme to the terminal and page, showing its background image only once
 * the image is confirmed to load. The theme is rendered without the image
 * immediately (synchronously, before this function first awaits); when
 * hasBackgroundImage is true, /background is then loaded and the theme re-rendered
 * with the image only if that succeeds. If the server rejects the request (bad
 * token, missing file, unsupported type), the theme stays rendered as if it had no
 * background image. themeName selects which theme's image /background serves (see
 * backgroundImageUrl). Resolves to whether the image was applied.
 */
export async function applyThemeWithBackground(
    theme: ThemeConfig | ThemeActivateResponse,
    term: Terminal,
    hasBackgroundImage: boolean,
    themeName: string
): Promise<boolean> {
    const requestId = ++backgroundRequestId;
    renderTheme(theme, term, false, themeName);
    if (!hasBackgroundImage) return false;

    const loaded = await loadBackgroundImage(pageBackgroundImageUrl(themeName, theme.backgroundImage));
    if (requestId !== backgroundRequestId) return false;
    if (!loaded) {
        console.warn("[b3tty] background image could not be loaded (see the server log); showing the theme without it");
        return false;
    }
    renderTheme(theme, term, true, themeName);
    return true;
}

/**
 * Applies a resolved theme (from a fetch response or WebSocket broadcast) to the
 * live xterm.js Terminal and page styles, and updates activeTheme.current. Shared
 * by every runtime theme-apply path so background-image handling (see
 * applyThemeWithBackground) stays in sync across all of them. Returns the menu bar
 * colors derived from the theme so callers can apply them as needed.
 */
export function applyResolvedTheme(
    name: string,
    themeResp: ThemeActivateResponse,
    term: Terminal,
    activeTheme: ActiveTheme
): MenuBarColors {
    void applyThemeWithBackground(themeResp, term, themeResp.hasBackgroundImage, name);
    activeTheme.current = name;
    activeTheme.colors = menuBarColors(themeResp);
    return activeTheme.colors;
}

/**
 * The active theme as tracked by main(): current is its name ("" for no theme), and
 * colors the menu bar colors derived from it, set by applyResolvedTheme — absent until
 * the theme first changes, when config.theme still describes it.
 */
export interface ActiveTheme {
    current: string;
    colors?: MenuBarColors;
}

/**
 * Applies theme lists pushed by the server in a "themes" control message, sent when a
 * theme is imported, copied, or deleted, here or from the b3tty theme CLI, or returned
 * by those requests: updates config, which the command palette and theme dialogs read,
 * and rebuilds the menu bar's Themes menu when there is one.
 */
export function applyThemeLists(
    lists: ThemeLists,
    menuBar: B3ttyMenuBar | null,
    config: TermConfig,
    activeTheme: ActiveTheme
): void {
    config.themeNames = lists.themeNames;
    config.themes = lists.themes;
    menuBar?.setup(
        config.themeNames,
        config.profileNames ?? [],
        activeTheme.colors ?? menuBarColors(config.theme),
        menuBarMode(config)
    );
}

/**
 * Applies a theme received via WebSocket broadcast to the live terminal session.
 * Called when the server pushes a "theme" control message — for example when the
 * theme is changed via `b3tty theme set` from the CLI. Updates the xterm.js theme,
 * page background styles, and menu bar colors. When menuBar is null the color
 * update is skipped.
 */
export function applyThemeBroadcast(
    name: string,
    themeResp: ThemeActivateResponse,
    term: Terminal,
    menuBar: B3ttyMenuBar | null,
    activeTheme: { current: string }
): void {
    const colors = applyResolvedTheme(name, themeResp, term, activeTheme);
    menuBar?.updateColors(colors);
}

/** Turns the alternate screen on, ahead of a replay that starts in it. */
export const ALT_SCREEN_ON = "\x1b[?1049h";

/**
 * The text to write for a replay: the replay, preceded by ALT_SCREEN_ON when it
 * starts in the alternate screen (see replayStartsInAltScreen). The terminal is
 * reset just before, so the replay draws on a clean screen.
 */
export function replayText(replay: string, altScreenAtEnd: boolean): string {
    return replayStartsInAltScreen(replay, altScreenAtEnd) ? ALT_SCREEN_ON + replay : replay;
}

/** How long the resize nudge holds the nudged size before going back. */
export const RESIZE_NUDGE_HOLD_MS = 100;

/**
 * Wraps socket for keyboard input (initTerm's onData), dropping whatever is sent
 * while paused() is true. Used while the replay is written: replayed output holds
 * the queries programs sent long ago (device attributes, cursor position, colors,
 * mode reports), and xterm.js answers each one through onData, which would type
 * those answers into whatever is running now.
 */
export function gatedSocket(socket: SocketLike, paused: () => boolean): SocketLike {
    return {
        get readyState() {
            return socket.readyState;
        },
        send(data: string) {
            if (!paused()) socket.send(data);
        },
    };
}

/**
 * Builds the optional debug timing hooks used to measure keypress round-trip latency.
 * When debug is false both fields are undefined, adding no overhead to normal operation.
 * onBeforeSend fires immediately before socket.send; writeCallback fires after xterm.js
 * finishes rendering the PTY response. keypressTime is captured in the closure so the
 * two hooks share state without leaking it into main().
 */
export function buildDebugHooks(debug: boolean): { onBeforeSend?: () => void; writeCallback?: () => void } {
    if (!debug) return {};
    let keypressTime: number | null = null;
    return {
        onBeforeSend: () => {
            keypressTime = performance.now();
        },
        writeCallback: () => {
            if (keypressTime !== null) {
                const elapsed = (performance.now() - keypressTime).toFixed(2);
                console.log(`[b3tty] keypress round-trip: ${elapsed}ms`);
                keypressTime = null;
            }
        },
    };
}

/**
 * Sends a JSON resize message over the WebSocket if it is open (readyState === 1).
 */
export function sendResizeMessage(socket: SocketLike, cols: number, rows: number): void {
    if (socket.readyState === 1) {
        socket.send(JSON.stringify({ type: "resize", cols, rows }));
    }
}

/**
 * Returns the element with the given id or throws a descriptive error if it is absent.
 * Prefer this over getElementById(id)! so missing elements produce clear failure messages
 * rather than cryptic null-dereference errors deep inside a handler.
 */
export function requireElement(id: string): HTMLElement {
    const el = document.getElementById(id);
    if (!el) throw new Error(`Required element #${id} not found`);
    return el;
}

/**
 * Returns the element with the given id if it exists and matches the given type
 * guard, or null otherwise. Used to look up optional overlay components (theme
 * picker/editor, profile/settings editors) that may be absent from the page.
 */
function getOverlay<T>(id: string, guard: (el: Element) => el is HTMLElement & T): (HTMLElement & T) | null {
    const el = document.getElementById(id);
    return el && guard(el) ? el : null;
}

/**
 * Constructs and returns a configured xterm.js Terminal from the given TermConfig.
 *
 * Builds the xterm.js theme from config.theme, always without the background
 * image: main() applies that afterwards via applyThemeWithBackground, once the
 * image is confirmed to load. Terminal options (font, dimensions, cursor behavior,
 * transparency) are derived via buildTermOptions. The returned Terminal is ready
 * to be mounted with term.open().
 */
export function terminalFactory(config: TermConfig): Terminal {
    const theme = buildTheme(config.theme);

    // Always enable transparency so themes with background images can be switched
    // to at runtime without requiring a page reload.
    const termOptions = buildTermOptions(config, theme, true);

    return new Terminal(termOptions);
}

/**
 * Registers terminal event listeners for keyboard input and the bell.
 * Idempotent — subsequent calls are no-ops once term._initialized is true.
 * bellElement is passed in so the function can be tested without a real DOM.
 * onBeforeSend, when provided, is called immediately before each socket.send —
 * used by debug timing to record the keypress timestamp.
 */
export function initTerm(
    term: TerminalLike,
    socket: SocketLike,
    bellElement: BellElementLike,
    onBeforeSend?: () => void
): void {
    if (term._initialized) return;
    term._initialized = true;

    term.onData((chunk) => {
        if (onBeforeSend !== undefined) onBeforeSend();
        socket.send(chunk);
    });

    term.onBell(() => {
        bellElement.style.display = "block";
        setTimeout(() => {
            bellElement.style.display = "none";
        }, 500);
    });
}

/**
 * Applies theme-driven background and profile label styles to the page.
 * Called on initial load and on theme change. When hasBackgroundImage is true,
 * the body receives a gradient tint of the theme background over the background
 * image (alpha from backgroundImageAlpha) and the xterm viewport is made transparent; otherwise the container gets a
 * solid background color and the body/style-element overrides are cleared.
 * themeName selects which theme's image the CSS references (see backgroundImageUrl);
 * it only matters when hasBackgroundImage is true.
 */
export function applyThemeStyles(
    theme: {
        background?: string;
        foreground?: string;
        backgroundImage?: string;
        backgroundImageTransparency?: number;
    },
    hasBackgroundImage: boolean,
    themeName = ""
): void {
    const containerEl = requireElement("container");

    if (hasBackgroundImage) {
        const bgColor = withAlpha(theme.background || "", backgroundImageAlpha(theme));
        document.body.style.background = `linear-gradient(${bgColor}, ${bgColor}), url('${pageBackgroundImageUrl(themeName, theme.backgroundImage)}') center / cover fixed no-repeat`;
        let bgStyle = document.getElementById("b3tty-bg-style") as HTMLStyleElement | null;
        if (!bgStyle) {
            bgStyle = document.createElement("style");
            bgStyle.id = "b3tty-bg-style";
            document.head.appendChild(bgStyle);
        }
        // Let the background image show through xterm's viewport. The viewport's
        // native scrollbar is hidden for every theme in terminal.css (xterm.js 6
        // draws its own), so making it transparent needs no scrollbar styling here.
        bgStyle.textContent = `#terminal .xterm-viewport { background-color: transparent !important; }`;
        containerEl.style.background = "";
    } else {
        document.body.style.background = "";
        document.getElementById("b3tty-bg-style")?.remove();
        containerEl.style.background = theme.background || "";
    }

    // Colored even while empty (terminal.css hides it then), since the tab fills it
    // in from its session's profile once attached (see profileLabel).
    const profileEl = requireElement("profile");
    profileEl.style.color = setLight(theme.foreground);
    profileEl.style.background = hasBackgroundImage ? "" : setDark(theme.background);
}

/**
 * The bottom-left profile label for a session's profile: "" (hidden) for the
 * default profile, as the page template does. The tab sets it from the session it
 * attached to, since the page only knows the profile its own URL named, which a
 * persistent session's URL (new, attached from the session manager, reloaded, or
 * re-attached after a restart) doesn't carry.
 */
export function profileLabel(profile: string): string {
    return profile && profile !== "default" ? `Profile: ${profile}` : "";
}

/**
 * Makes the terminal look and act live or not. While input can't reach a session
 * (taken over, reconnecting, given up, ended), keyboard input is disabled and the
 * cursor hidden, focused or not, so a dead tab doesn't look like a live one. Going
 * live shows the cursor again explicitly: term.reset() doesn't (xterm clears the
 * hidden flag only on RIS or DECSTR). terminal.ts goes live on "attached", before
 * the replay is written, so a replay that hides the cursor (a full-screen program)
 * still wins.
 */
export function setTerminalActive(
    term: Pick<TerminalLike, "write"> & { options: ITerminalOptions; blur(): void },
    active: boolean
): void {
    term.options.disableStdin = !active;
    term.options.cursorInactiveStyle = active ? "outline" : "none";
    if (active) {
        term.write(SHOW_CURSOR);
    } else {
        term.write(HIDE_CURSOR);
        term.blur();
    }
}

/** DECTCEM on: shows the cursor. */
export const SHOW_CURSOR = "\x1b[?25h";

/** DECTCEM off: hides the cursor until SHOW_CURSOR (term.reset() keeps it hidden). */
export const HIDE_CURSOR = "\x1b[?25l";

/**
 * Applies all config-driven styles to the page: CSS custom properties for font,
 * the container background, and the profile label colors. The background image,
 * if any, is not applied here: main() does that via applyThemeWithBackground once
 * the image is confirmed to load. Kept separate from main() so DOM-style concerns
 * don't obscure the connection setup flow.
 */
export function applyPageStyles(config: TermConfig): void {
    document.documentElement.style.setProperty("--b3tty-font-size", `${config.fontSize}px`);
    document.documentElement.style.setProperty("--b3tty-font-family", buildFontFamilyCssVar(config.fontFamily));
    document.documentElement.style.setProperty("--b3tty-font-features", ligatureFeatures(config.ligatures ?? false));
    applyThemeStyles(config.theme, false);
}

/**
 * Activates a theme already in the Themes menu by fetching its config from the server,
 * applying it to the terminal and page styles, and updating the menu bar colors (skipped
 * when menuBar is null). activeTheme is a ref object whose `current` field tracks the
 * last successfully applied theme name; if name matches the current value this returns
 * early without making a network request. `current` is updated after each successful change.
 */
export async function activateTheme(
    name: string,
    term: Terminal,
    menuBar: B3ttyMenuBar | null,
    activeTheme: { current: string }
): Promise<void> {
    if (name === activeTheme.current) return;
    let newTheme: ThemeActivateResponse;
    try {
        newTheme = await postThemeConfig(name);
    } catch {
        return;
    }

    // Not inlined into the optional call: `?.` would skip applying the theme when menuBar is null.
    const colors = applyResolvedTheme(name, newTheme, term, activeTheme);
    menuBar?.updateColors(colors);
}

/**
 * Handles a b3tty-theme-change event from the menu bar by activating the selected theme.
 */
export async function handleThemeChange(
    e: Event,
    term: Terminal,
    menuBar: B3ttyMenuBar,
    activeTheme: { current: string }
): Promise<void> {
    const { name } = (e as CustomEvent<{ name: string }>).detail;
    await activateTheme(name, term, menuBar, activeTheme);
}

/**
 * The query string for a new tab that opens a new session (never this tab's):
 * the page's parameters without session, token and mode, plus the run token
 * (null in no-auth mode) and `set`. A persistent tab's URL carries its session
 * and that session's own token, which is good for that session only, so the new
 * tab gets the run token, the only one that opens a new session. Returns "" for
 * no parameters.
 */
export function newTabSearch(search: string, runToken: string | null, set: Record<string, string> = {}): string {
    const params = new URLSearchParams(search);
    params.delete("session");
    params.delete("token");
    params.delete("mode");
    if (runToken) params.set("token", runToken);
    for (const [key, value] of Object.entries(set)) params.set(key, value);
    const query = params.toString();
    return query ? `?${query}` : "";
}

/**
 * The URL of a new tab on a quick session (New Quick Session): mode=quick makes /ws
 * open a quick one whatever default-session says. Its token is the run
 * token, as any quick tab's is.
 */
export function quickSessionUrl(search: string, runToken: string | null): string {
    return `/${newTabSearch(search, runToken, { mode: "quick" })}`;
}

/**
 * The URL of a new tab attached to the persistent session id, carrying the session's
 * own token from POST /sessions ("" in no-auth mode) and never the run token, which
 * the tab gets over its WebSocket instead.
 */
export function persistentSessionUrl(id: string, sessionToken: string): string {
    const params = new URLSearchParams({ session: id });
    if (sessionToken) params.set("token", sessionToken);
    return `/?${params.toString()}`;
}

/**
 * The URL of a new tab attached to the persistent session id from the session
 * manager, which has no copy of the session's own token (GET /sessions never
 * returns one), so the tab is opened with the run token (null in no-auth mode).
 * The server's "attached" message then hands that tab the session's own token,
 * which replaces the run token in its URL, so reloads and bookmarks keep working
 * after a restart. Only the session's id and the token go in: no profile, which
 * the page would otherwise apply, and no mode.
 */
export function attachSessionUrl(id: string, runToken: string | null): string {
    const params = new URLSearchParams({ session: id });
    if (runToken) params.set("token", runToken);
    return `/?${params.toString()}`;
}

/**
 * The prepare step of Attach in the session manager: checks the session is still
 * there to attach to (which also shows the server answers and the token works),
 * then returns its tab's URL. Throws with the reason otherwise.
 */
export async function prepareAttach(
    id: string,
    list: () => Promise<SessionInfo[]>,
    runToken: string | null
): Promise<string> {
    const s = (await list()).find((x) => x.id === id);
    if (!s) throw new Error("the session has ended");
    if (s.mode !== "persistent") throw new Error("a quick session belongs to its own tab");
    if (s.state === "not-responding" || s.state === "needs-old-version") {
        throw new Error("the session can only be ended");
    }
    return attachSessionUrl(id, runToken);
}

/**
 * The POST /sessions body for New Persistent Session: this tab's size, so the new
 * session's first prompt is drawn at the size its tab will have, and the page's
 * profile when it names one (otherwise the server uses the default profile).
 */
export function newSessionRequest(search: string, cols: number, rows: number): CreateSessionRequest {
    const req: CreateSessionRequest = { cols, rows };
    const profile = new URLSearchParams(search).get("profile");
    if (profile) req.profile = profile;
    return req;
}

/**
 * Opens the named profile in a new tab on a new session, preserving the page's other
 * query parameters.
 */
export function openProfileTab(name: string): void {
    const search = window.location.search;
    window.open(`/${newTabSearch(search, apiToken(search), { profile: name })}`, "_blank");
}

/**
 * Handles a b3tty-profile-change event by opening the selected profile in a new tab.
 */
export function handleProfileChange(e: Event): void {
    const { name } = (e as CustomEvent<{ name: string }>).detail;
    openProfileTab(name);
}

/**
 * Refreshes the menu bar after a theme change that may have added a new theme to
 * the Themes menu. When the response includes an updated themeNames list, config
 * and the menu bar are rebuilt with it; otherwise only the menu bar colors are updated.
 * An updated themes list (a newly created theme) is recorded in config either way.
 * config is updated even when menuBar is null (menu bar disabled), since the command
 * palette builds its theme list from it.
 */
function refreshMenuBarThemeNames(
    newTheme: ThemeActivateResponse,
    menuBar: B3ttyMenuBar | null,
    config: TermConfig,
    colors: MenuBarColors
): void {
    if (newTheme.themes) config.themes = newTheme.themes;
    if (newTheme.themeNames) {
        config.themeNames = newTheme.themeNames;
        menuBar?.setup(config.themeNames, config.profileNames ?? [], colors, menuBarMode(config));
    } else {
        menuBar?.updateColors(colors);
    }
}

/**
 * Handles a b3tty-theme-selected event from the B3ttyThemePicker overlay by posting
 * the chosen theme to /add-theme, applying it to the terminal and page styles, and
 * refreshing the menu bar. If the server returns an updated themeNames list, the menu
 * bar is fully rebuilt; otherwise only its colors are updated. `activeTheme.current` is
 * updated after each successful selection. On failure, the picker is closed without
 * changing the active theme.
 */
export async function handleThemeSelected(
    e: Event,
    term: Terminal,
    menuBar: B3ttyMenuBar | null,
    picker: B3ttyThemePicker,
    config: TermConfig,
    activeTheme: { current: string }
): Promise<void> {
    const { name } = (e as CustomEvent<{ name: string }>).detail;
    let newTheme: ThemeActivateResponse;
    try {
        newTheme = await postAddTheme(name);
    } catch {
        picker.close();
        return;
    }
    picker.close();

    const colors = applyResolvedTheme(name, newTheme, term, activeTheme);
    refreshMenuBarThemeNames(newTheme, menuBar, config, colors);
}

/**
 * Updates the menu bar after a profile is saved or deleted.
 * Called when b3tty-profile-editor dispatches "b3tty-profile-edited".
 */
export async function handleProfileEdited(e: Event, menuBar: B3ttyMenuBar | null, config: TermConfig): Promise<void> {
    const { response } = (e as CustomEvent<{ name: string | null; response: EditProfileResponse }>).detail;
    config.profileNames = response.profileNames;
    menuBar?.setup(config.themeNames ?? [], config.profileNames, menuBarColors(config.theme), menuBarMode(config));
}

/**
 * Applies an edited or newly created theme to the terminal and menu bar.
 * Called when the b3tty-theme-editor dispatches "b3tty-theme-edited". The full
 * ThemeActivateResponse is carried in the event detail so no extra fetch is needed.
 */
export async function handleThemeEdited(
    e: Event,
    term: Terminal,
    menuBar: B3ttyMenuBar | null,
    config: TermConfig,
    activeTheme: { current: string }
): Promise<void> {
    const { name, response: newTheme } = (e as CustomEvent<{ name: string; response: ThemeActivateResponse }>).detail;

    const colors = applyResolvedTheme(name, newTheme, term, activeTheme);

    refreshMenuBarThemeNames(newTheme, menuBar, config, colors);
}

/**
 * Applies saved terminal settings (font) to the live xterm.js Terminal.
 * When the session started in fixed-size mode (auto-resize false), rows and columns
 * are also applied live via term.resize(); the registered term.onResize listener
 * propagates the new dimensions to the server PTY over WebSocket.
 * shades, when given, is turned on or off to match t.translucentShades.
 */
export function applyTerminalSettings(
    t: TerminalClient,
    term: Terminal,
    config: TermConfig,
    shades?: Pick<ShadeSwapper, "setEnabled">
): void {
    if (t.fontFamily) {
        term.options.fontFamily = buildFontFamily(t.fontFamily);
        document.documentElement.style.setProperty("--b3tty-font-family", buildFontFamilyCssVar(t.fontFamily));
    }
    if (t.fontSize > 0) {
        term.options.fontSize = t.fontSize;
        document.documentElement.style.setProperty("--b3tty-font-size", `${t.fontSize}px`);
    }
    document.documentElement.style.setProperty("--b3tty-font-features", ligatureFeatures(t.ligatures));
    config.fontFamily = t.fontFamily;
    config.fontSize = t.fontSize;
    config.ligatures = t.ligatures;
    shades?.setEnabled(t.translucentShades);
    config.translucentShades = t.translucentShades;
    if (!config.autoResize) {
        config.rows = t.rows;
        config.columns = t.columns;
        term.resize(t.columns, t.rows);
    }
    config.autoResize = t.autoResize;
}

export function handleSettingsEdited(
    e: Event,
    term: Terminal,
    config: TermConfig,
    shades?: Pick<ShadeSwapper, "setEnabled">
): void {
    const { response } = (e as CustomEvent<{ response: SettingsConfig }>).detail;
    applyTerminalSettings(response.terminal, term, config, shades);
}

/**
 * Returns true for the command palette's keyboard shortcut, Ctrl+Shift+;. Matched on
 * `code` rather than `key`, since Shift+; produces ":" (or another character on
 * non-US layouts).
 */
export function isCommandPaletteShortcut(
    e: Pick<KeyboardEvent, "ctrlKey" | "shiftKey" | "altKey" | "metaKey" | "code">
): boolean {
    return e.ctrlKey && e.shiftKey && !e.altKey && !e.metaKey && e.code === "Semicolon";
}

/** Shown when the browser refuses to open a new session's tab. */
export const POPUP_BLOCKED_MESSAGE = "The browser blocked the new tab. Allow pop-ups for b3tty, then try again.";

/**
 * The reason a new session's tab couldn't be opened. fetch rejects with a TypeError
 * when the request never got an answer (the server is down or unreachable), whose
 * browser-specific message ("Failed to fetch", "Load failed") says nothing useful;
 * any other error carries the server's reason.
 */
export function sessionErrorReason(err: unknown): string {
    if (err instanceof TypeError) return "the b3tty server isn't reachable";
    return err instanceof Error ? err.message : String(err);
}

/** The part of a browser window openSessionTab uses. */
export interface SessionTab {
    opener: unknown;
    location: { href: string };
    close(): void;
}

/**
 * Opens a new session's tab: a blank tab at once, since pop-up blockers allow
 * window.open only synchronously in a click or key handler, then, once prepare
 * resolves with the session's URL, points the tab at it. If prepare fails (the
 * server is down, or refused), the blank tab is closed and onError gets the
 * message to show, prefixed by what; a blocked tab gets POPUP_BLOCKED_MESSAGE
 * and prepare isn't run. Resolves once the tab is pointed or closed.
 */
export async function openSessionTab(
    open: () => SessionTab | null,
    prepare: () => Promise<string>,
    what: string,
    onError: (message: string) => void
): Promise<void> {
    const tab = open();
    if (!tab) {
        onError(POPUP_BLOCKED_MESSAGE);
        return;
    }
    tab.opener = null;
    try {
        tab.location.href = await prepare();
    } catch (err) {
        tab.close();
        onError(`Couldn't ${what}: ${sessionErrorReason(err)}`);
    }
}

/**
 * A command palette entry together with the action it runs.
 */
export interface RunnableCommand extends PaletteCommand {
    run(): void;
}

/**
 * The actions command palette entries can run, supplied by main().
 */
export interface PaletteActions {
    openThemePicker(): void;
    openThemeEditor(): void;
    openThemeImport(): void;
    openThemeExport(): void;
    /** Opens the theme editor on the active theme and starts Copy…. */
    openThemeCopy(): void;
    /** Opens the theme editor on the active theme and starts Delete…. */
    openThemeDelete(): void;
    openProfileEditor(): void;
    openSettings(): void;
    openAbout(): void;
    activateTheme(name: string): void;
    openProfile(name: string): void;
    /** Creates a persistent session and opens it in a new tab. */
    newPersistentSession(): void;
    /** Opens a new tab on a quick session. */
    newQuickSession(): void;
    /**
     * Opens the session manager (attach to a session, end one). Undefined while
     * there is none, which leaves attach:session out of the palette.
     */
    openSessionManager?: (() => void) | undefined;
}

/**
 * Builds the command palette's command list from the current config. Called on every
 * open, so themes and profiles added since page load (which the theme/profile handlers
 * record in config) are always listed. Themes come from config.themeNames (the Themes
 * menu); profiles exclude "default", matching the Profiles menu. Labels are prefixed by
 * kind (select:/edit:/import:/export:/copy:/delete:/b3tty: for commands that open a dialog,
 * theme:/profile: for ones that act directly) so the two are easy to tell apart. The
 * Sessions commands are new:persistent-session and new:quick-session, which open a new
 * tab, and attach:session, which opens the session manager.
 */
export function buildPaletteCommands(
    config: Pick<TermConfig, "themeNames" | "profileNames">,
    actions: PaletteActions
): RunnableCommand[] {
    const commands: RunnableCommand[] = [
        { id: "open:theme-selector", label: "select:theme", group: "Themes", run: actions.openThemePicker },
        { id: "open:theme-editor", label: "edit:theme", group: "Themes", run: actions.openThemeEditor },
        { id: "open:theme-import", label: "import:theme", group: "Themes", run: actions.openThemeImport },
        { id: "open:theme-export", label: "export:theme", group: "Themes", run: actions.openThemeExport },
        { id: "open:theme-copy", label: "copy:theme", group: "Themes", run: actions.openThemeCopy },
        { id: "open:theme-delete", label: "delete:theme", group: "Themes", run: actions.openThemeDelete },
        { id: "open:profile-editor", label: "edit:profile", group: "Profiles", run: actions.openProfileEditor },
        { id: "open:settings", label: "b3tty:settings", group: "b3tty", run: actions.openSettings },
        { id: "open:about", label: "b3tty:about", group: "b3tty", run: actions.openAbout },
        {
            id: "session:new-persistent",
            label: "new:persistent-session",
            group: "Sessions",
            run: actions.newPersistentSession,
        },
        { id: "session:new-quick", label: "new:quick-session", group: "Sessions", run: actions.newQuickSession },
    ];
    if (actions.openSessionManager) {
        commands.push({
            id: "open:session-manager",
            label: "attach:session",
            group: "Sessions",
            run: actions.openSessionManager,
        });
    }
    for (const name of config.themeNames ?? []) {
        commands.push({
            id: `theme:${name}`,
            label: `theme:${name}`,
            group: "Themes",
            run: () => actions.activateTheme(name),
        });
    }
    for (const name of config.profileNames ?? []) {
        if (name === "default") continue;
        commands.push({
            id: `profile:${name}`,
            label: `profile:${name}`,
            group: "Profiles",
            run: () => actions.openProfile(name),
        });
    }
    return commands;
}

export const RECENT_COMMANDS_KEY = "b3tty-command-recents";
export const MAX_RECENT_COMMANDS = 10;

/**
 * Reads the command palette's recent command ids (most recent first) from storage.
 * Returns [] when storage is unavailable, throws, or holds anything unexpected.
 */
export function loadRecentCommandIds(storage: Pick<Storage, "getItem"> | null): string[] {
    try {
        const parsed: unknown = JSON.parse(storage?.getItem(RECENT_COMMANDS_KEY) ?? "[]");
        return Array.isArray(parsed) ? parsed.filter((id): id is string => typeof id === "string") : [];
    } catch {
        return [];
    }
}

/**
 * Moves id to the front of the stored recent command ids, keeping at most max entries.
 * Storage failures are ignored: recents are a convenience, never required.
 */
export function recordRecentCommandId(
    storage: Pick<Storage, "getItem" | "setItem"> | null,
    id: string,
    max = MAX_RECENT_COMMANDS
): void {
    const ids = [id, ...loadRecentCommandIds(storage).filter((r) => r !== id)].slice(0, max);
    try {
        storage?.setItem(RECENT_COMMANDS_KEY, JSON.stringify(ids));
    } catch {
        // ignored
    }
}

/**
 * Returns window.localStorage, or null when it is unavailable or access throws
 * (e.g. blocked site data).
 */
function pageStorage(): Storage | null {
    try {
        return typeof window !== "undefined" ? window.localStorage : null;
    } catch {
        return null;
    }
}

/**
 * Permanently disables and hides the terminal cursor after the WebSocket closes.
 * cursorInactiveStyle "none" hides the cursor when the terminal loses focus; the
 * focus listener ensures a subsequent click cannot briefly restore it.
 */
export function disableCursor(term: Terminal): void {
    term.options.cursorBlink = false;
    term.options.cursorInactiveStyle = "none";
    term.blur();
    term.textarea?.addEventListener("focus", () => term.blur());
}

/**
 * Main entry point. Wires together all terminal, WebSocket, and DOM interactions.
 */
export async function main(config: TermConfig): Promise<void> {
    // Kicked off immediately so these chunks download in parallel with terminal
    // setup below, instead of being parsed/evaluated as part of the same script
    // that has to run before the WebSocket can open. Neither the web components
    // (menu bar, dialogs, editors) nor the link/image addons are needed to
    // compute cols/rows or open the WebSocket.
    const componentsPromise = import("./components/index.ts");
    const extraAddonsPromise = Promise.all([import("@xterm/addon-web-links"), import("@xterm/addon-image")]);

    const { wsProtocol } = getProtocols(config.tls);

    applyPageStyles(config);

    const term = terminalFactory(config);
    term.open(requireElement("terminal"));
    const shades = new ShadeSwapper(term);
    shades.setEnabled(config.translucentShades ?? false);
    if (config.backgroundImage) void applyThemeWithBackground(config.theme, term, true, config.activeTheme ?? "");

    let fitAddon: FitAddon | undefined;
    if (config.autoResize ?? true) {
        fitAddon = new FitAddon();
        term.loadAddon(fitAddon);
        fitAddon.fit();
    }

    extraAddonsPromise
        .then(([{ WebLinksAddon }, { ImageAddon }]) => {
            term.loadAddon(new WebLinksAddon());
            term.loadAddon(new ImageAddon());
        })
        .catch((err) => console.warn("failed to load terminal addons:", err));

    // listenerController cleans up all DOM event listeners when the session ends.
    const listenerController = new AbortController();
    const { signal } = listenerController;

    const { onBeforeSend, writeCallback } = buildDebugHooks(!!config.debug);

    // refit re-fits the terminal to its container on the next animation frame —
    // used after layout-affecting changes such as menu bar open/close or settings edits.
    const refit = () => requestAnimationFrame(() => fitAddon?.fit());

    let menuBar: (HTMLElement & B3ttyMenuBar) | null = null;
    const activeTheme: ActiveTheme = { current: config.activeTheme ?? "" };

    // The connection state machine (connection-state.ts). A persistent tab's URL
    // names its session; it reconnects after a drop, so `socket` is replaced on
    // every attempt and everything else writes through `currentSocket`.
    const pageTitle = document.title;
    let conn: ConnectionState = initialConnectionState(parseSessionParams(window.location.search)?.session ?? null);
    let socket: WebSocket | null = null;
    const currentSocket: SocketLike = {
        get readyState() {
            return socket?.readyState ?? WebSocket.CLOSED;
        },
        send(data: string) {
            if (socket?.readyState === WebSocket.OPEN) socket.send(data);
        },
    };
    let decoder = new TextDecoder("utf-8");
    // Set by "attached" to the server's alternate-screen flag until the replay,
    // the next binary message (always sent, even empty), has been written.
    let replayAltScreen: boolean | null = null;
    // True from "attached" until xterm has parsed the replay; keyboard input,
    // including xterm's answers to replayed queries, is dropped meanwhile.
    let replaying = false;
    // The session's own token from "attached", when this tab's /ws authenticated
    // with the run token; it replaces the run token in the URL.
    let sessionToken: string | undefined;
    // The server's id for this tab's last attached connection, sent on a reconnect.
    let clientId: string | undefined;
    // The session this tab is attached to (quick or persistent), for the session
    // manager, which marks it and won't attach to it.
    let currentSession: string | null = null;
    // Set once the components chunk has loaded.
    let sessionManager: (HTMLElement & B3ttySessionManager) | null = null;
    const inputSocket = gatedSocket(currentSocket, () => replaying);
    let retryTimer: ReturnType<typeof setTimeout> | undefined;
    // Filled in once the components chunk has loaded; render() waits for it.
    let ui: { dialog: B3ttyDialog; badge: (HTMLElement & B3ttySessionBadge) | null } | null = null;
    let dialogPhase: ConnectionState["phase"] | null = null;
    // Whether the dialog on screen is the connection's, so render() may hide it.
    let connectionDialogOpen = false;

    const render = () => {
        if (!ui) return;
        const view = connectionView(conn);
        ui.badge?.setText(view.badge);
        const step = connectionDialogStep(view, conn.phase !== dialogPhase, connectionDialogOpen);
        dialogPhase = conn.phase;
        if (step?.kind === "show") {
            ui.dialog.show(step.message, { action: step.action, dismissable: step.dismissable });
            connectionDialogOpen = true;
        } else if (step?.kind === "hide") {
            ui.dialog.hide();
            connectionDialogOpen = false;
        }
    };

    // The resize nudge: once the replay has been drawn, resize the pty to a
    // slightly different size and back, so a full-screen program redraws over
    // it. Client side, since only the tab knows when the replay has been drawn
    // and what size it is now; the server already resizes to the /ws URL's size.
    const nudgeSize = (ws: WebSocket) => {
        if (socket !== ws) return;
        const nudged = nudgedSize(term.cols, term.rows);
        sendResizeMessage(currentSocket, nudged.cols, nudged.rows);
        setTimeout(() => {
            if (socket === ws) sendResizeMessage(currentSocket, term.cols, term.rows);
        }, RESIZE_NUDGE_HOLD_MS);
    };

    const onSession = (msg: SessionControl, ws: WebSocket) => {
        switch (msg.state) {
            case "attached":
                if (msg.runToken) setApiToken(msg.runToken);
                sessionToken = msg.sessionToken;
                clientId = msg.clientId;
                if (msg.session) {
                    currentSession = msg.session.id;
                    sessionManager?.setCurrent(currentSession);
                    requireElement("profile").textContent = profileLabel(msg.session.profile);
                }
                if (config.debug) console.log(`[b3tty] attached to session ${msg.session?.id ?? "?"}`);
                term.reset();
                decoder = new TextDecoder("utf-8");
                replayAltScreen = msg.altScreen ?? false;
                replaying = true;
                dispatch({ type: "attached", session: msg.session });
                return;
            case "taken-over":
                return dispatch({ type: "taken-over" });
            case "unavailable":
                return dispatch({ type: "unavailable" });
            case "exited":
                return dispatch({ type: "exited", code: msg.code });
            case "disconnected":
                return dispatch({ type: "host-lost" });
        }
    };

    // connect opens a WebSocket for the current state: a quick session, or an
    // attach to the persistent one (by id once known). cols/rows travel on the
    // /ws URL itself so the server can size the pty at upgrade time with no
    // separate /size round trip before the socket opens.
    const connect = () => {
        const wsUrl = buildWsUrl(
            wsProtocol,
            config.uri,
            config.port,
            term.cols,
            term.rows,
            window.location.search,
            conn.persistent ? conn.session : undefined,
            isReconnect(conn) ? { client: clientId } : undefined
        );
        const ws = new WebSocket(wsUrl);
        ws.binaryType = "arraybuffer";
        socket = ws;
        replayAltScreen = null;
        replaying = false;
        ws.onmessage = (event) => {
            if (socket !== ws) return;
            if (replayAltScreen !== null && event.data instanceof ArrayBuffer) {
                const replay = decoder.decode(event.data, { stream: true });
                const text = replayText(replay, replayAltScreen);
                replayAltScreen = null;
                // The callback runs once xterm has parsed the replay, and with it
                // answered any queries in it.
                term.write(text, () => {
                    if (socket !== ws) return;
                    replaying = false;
                    writeCallback?.();
                    if (conn.persistent) nudgeSize(ws);
                });
                return;
            }
            handleSocketMessage(
                event as SocketMessageEvent,
                decoder,
                term,
                writeCallback,
                (t) => {
                    applyTerminalSettings(t, term, config, shades);
                    refit();
                },
                (name, themeResp) => {
                    applyThemeBroadcast(name, themeResp, term, menuBar, activeTheme);
                },
                (lists) => applyThemeLists(lists, menuBar, config, activeTheme),
                (msg) => onSession(msg, ws),
                (sessions) => {
                    dispatch({ type: "sessions", sessions });
                    sessionManager?.update(sessions);
                }
            );
        };
        ws.onclose = (event) => {
            if (socket !== ws) return;
            socket = null;
            if (config.debug) console.log("Socket closed");
            dispatch({ type: "socket-closed", clean: event.wasClean });
        };
        ws.onerror = (event) => {
            if (config.debug) console.log("A socket error occurred: ", event);
        };
        ws.onopen = () => {
            if (config.debug) console.log("Socket opened");
        };
    };

    // dispatch runs an action through the reducer and acts on the transition.
    function dispatch(action: ConnectionAction): void {
        const prev = conn;
        conn = connectionReducer(prev, action);
        if (conn === prev) return;
        if (conn.phase === "connecting" && prev.phase !== "connecting") {
            connect();
        } else if (conn.phase === "reconnecting" && prev.phase !== "reconnecting") {
            clearTimeout(retryTimer);
            const delay = reconnectDelay(conn.attempt);
            if (config.debug) console.log(`[b3tty] reconnecting in ${delay}ms (attempt ${conn.attempt})`);
            retryTimer = setTimeout(() => dispatch({ type: "retry" }), delay);
        }
        if (conn.persistent && conn.phase === "attached" && prev.phase !== "attached") {
            // Keep the session (by id, so a rename can't strand it) and its token in
            // the URL, so a reload or bookmark re-attaches, even after a restart.
            const search = sessionSearch(window.location.search, conn.session, sessionToken);
            if (search !== window.location.search) {
                history.replaceState(history.state, "", `${window.location.pathname}${search}${window.location.hash}`);
            }
        }
        if (conn.nickname !== prev.nickname || conn.phase !== prev.phase) {
            document.title = sessionTitle(conn.nickname, pageTitle);
        }
        if (acceptsInput(conn) !== acceptsInput(prev)) setTerminalActive(term, acceptsInput(conn));
        if (conn.phase === "ended" || conn.phase === "closed" || conn.phase === "unavailable") {
            listenerController.abort();
            disableCursor(term);
            term.writeln(conn.phase === "unavailable" ? "[session unavailable]" : "[exited]");
        }
        render();
    }

    connect();

    const components = await componentsPromise;

    const dialogEl = requireElement("dialog");
    if (!components.isB3ttyDialog(dialogEl)) throw new Error("Element #dialog is not a B3ttyDialog");
    ui = { dialog: dialogEl, badge: getOverlay("session-badge", components.isB3ttySessionBadge) };
    // Re-attach (after a take-over) and Retry (after giving up reconnecting).
    dialogEl.addEventListener("b3tty-dialog-action", () => {
        dispatch({ type: "reattach" });
        term.focus();
    });
    render();

    const bellElement = requireElement("bell");
    initTerm(term, inputSocket, bellElement, onBeforeSend);

    const menuBarEl = document.getElementById("menubar");
    if (menuBarEl) {
        if (!components.isB3ttyMenuBar(menuBarEl)) throw new Error("Element #menubar is not a B3ttyMenuBar");
        menuBar = menuBarEl;
        menuBar.setup(
            config.themeNames ?? [],
            config.profileNames ?? [],
            menuBarColors(config.theme),
            menuBarMode(config)
        );
    }

    // The overlays are present whether or not the menu bar is, since the command
    // palette can open them too.
    const picker = getOverlay("theme-picker", components.isB3ttyThemePicker);
    const editor = getOverlay("theme-editor", components.isB3ttyThemeEditor);
    const profileEditor = getOverlay("profile-editor", components.isB3ttyProfileEditor);
    const settingsEditor = getOverlay("settings-editor", components.isB3ttySettingsEditor);
    const aboutDialog = getOverlay("about-dialog", components.isB3ttyAboutDialog);
    const importDialog = getOverlay("theme-import-dialog", components.isB3ttyThemeImportDialog);
    const exportDialog = getOverlay("theme-export-dialog", components.isB3ttyThemeExportDialog);
    const palette = getOverlay("command-palette", components.isB3ttyCommandPalette);
    sessionManager = getOverlay("session-manager", components.isB3ttySessionManager);
    const manager = sessionManager;

    // The source of the active theme, which decides what can be done with it.
    const activeSource = () => config.themes?.find((t) => t.name === activeTheme.current)?.source;
    // Both session commands open their tab through openSessionTab, which must run
    // synchronously in the click or key handler for window.open to be allowed.
    const openBlankTab = () => window.open("", "_blank");
    // The message replaces any connection dialog, so a reconnect attempt's render
    // leaves it up until the user dismisses it.
    const showSessionError = (message: string) => {
        dialogEl.show(message);
        connectionDialogOpen = false;
    };
    const actions: PaletteActions = {
        openThemePicker: () => picker?.open(config.themes ?? []),
        openThemeEditor: () => editor?.open(config.themes ?? []),
        openThemeImport: () => importDialog?.open(),
        // From the palette there is no editor open, so the saved active theme is exported.
        openThemeExport: () => exportDialog?.open(activeTheme.current, { source: activeSource() }),
        openThemeCopy: () => editor?.open(config.themes ?? [], { select: activeTheme.current, action: "copy" }),
        openThemeDelete: () => editor?.open(config.themes ?? [], { select: activeTheme.current, action: "delete" }),
        openProfileEditor: () => profileEditor?.open((config.profileNames ?? []).filter((n) => n !== "default")),
        openSettings: () => {
            void getSettings().then((settings) => {
                settingsEditor?.open(settings);
            });
        },
        openAbout: () => aboutDialog?.open(),
        activateTheme: (name) => void activateTheme(name, term, menuBar, activeTheme),
        openProfile: openProfileTab,
        // Both open a new tab, so this tab's session is never replaced. The tab is
        // opened here, in the click or key handler, before anything is awaited, or
        // pop-up blockers would stop it.
        newPersistentSession: () =>
            void openSessionTab(
                openBlankTab,
                async () => {
                    const created = await postCreateSession(
                        newSessionRequest(window.location.search, term.cols, term.rows)
                    );
                    return persistentSessionUrl(created.id, created.token);
                },
                "start a persistent session",
                showSessionError
            ),
        // A quick session is created by the new tab's own /ws, so this only checks
        // the server answers (an authenticated GET /sessions) before pointing the tab
        // at it; otherwise the tab would open on an error page.
        newQuickSession: () =>
            void openSessionTab(
                openBlankTab,
                async () => {
                    await getSessions();
                    const search = window.location.search;
                    return quickSessionUrl(search, apiToken(search));
                },
                "open a quick session",
                showSessionError
            ),
        // Undefined without the dialog, which leaves Attach to Session… out of the
        // Session menu and the palette.
        openSessionManager: manager ? () => manager.open(currentSession) : undefined,
    };
    if (menuBar) menuBar.sessionManager = actions.openSessionManager !== undefined;

    // Closing any menu dialog (Cancel, or OK after a successful save) returns focus to
    // the terminal, like the command palette. The connection-closed dialog is excluded.
    // The import/export dialogs only dispatch b3tty-overlay-close when opened without an
    // opener (from the palette); opened from the theme editor, they refocus it instead.
    for (const overlay of [
        picker,
        editor,
        profileEditor,
        settingsEditor,
        aboutDialog,
        importDialog,
        exportDialog,
        manager,
    ]) {
        overlay?.addEventListener("b3tty-overlay-close", () => term.focus(), { signal });
    }

    if (picker) {
        picker.addEventListener(
            "b3tty-theme-selected",
            (e) => handleThemeSelected(e, term, menuBar, picker, config, activeTheme),
            { signal }
        );
    }
    if (editor) {
        editor.addEventListener("b3tty-theme-edited", (e) => handleThemeEdited(e, term, menuBar, config, activeTheme), {
            signal,
        });
        editor.addEventListener(
            "b3tty-open-theme-import",
            (e) => importDialog?.open((e as CustomEvent<ThemeImportRequest>).detail.opener),
            { signal }
        );
        editor.addEventListener(
            "b3tty-themes-changed",
            (e) => applyThemeLists((e as CustomEvent<ThemeLists>).detail, menuBar, config, activeTheme),
            { signal }
        );
        editor.addEventListener(
            "b3tty-open-theme-export",
            (e) => {
                const { name, unsavedChanges, opener } = (e as CustomEvent<ThemeExportRequest>).detail;
                exportDialog?.open(name, { unsavedChanges, opener });
            },
            { signal }
        );
    }
    // After an import the theme editor shows the new theme: refreshed in place when the
    // import was started from it, opened on it otherwise (from the command palette).
    importDialog?.addEventListener(
        "b3tty-theme-imported",
        (e) => {
            const { response, opener } = (e as CustomEvent<ThemeImportedDetail>).detail;
            applyThemeLists(response, menuBar, config, activeTheme);
            if (opener && editor?.hasAttribute("open")) void editor.refresh(response.themes, response.name);
            else editor?.open(response.themes, { select: response.name });
        },
        { signal }
    );
    // Attach in the session manager: dispatched synchronously in its click
    // handler, so the blank tab can still be opened here. The tab gets the run
    // token, which its "attached" message swaps for the session's own.
    manager?.addEventListener(
        "b3tty-attach-session",
        (e) => {
            const { id } = (e as CustomEvent<AttachSessionDetail>).detail;
            void openSessionTab(
                openBlankTab,
                () => prepareAttach(id, getSessions, apiToken(window.location.search)),
                "attach to the session",
                showSessionError
            );
        },
        { signal }
    );
    if (profileEditor) {
        profileEditor.addEventListener("b3tty-profile-edited", (e) => handleProfileEdited(e, menuBar, config), {
            signal,
        });
    }
    if (settingsEditor) {
        settingsEditor.addEventListener(
            "b3tty-settings-edited",
            (e) => {
                handleSettingsEdited(e, term, config, shades);
                refit();
            },
            { signal }
        );
    }

    if (menuBarEl && menuBar) {
        const bar = menuBar;
        menuBarEl.addEventListener("b3tty-menubar-open", refit, { signal });
        menuBarEl.addEventListener("b3tty-menubar-close", refit, { signal });
        menuBarEl.addEventListener("b3tty-theme-change", (e) => handleThemeChange(e, term, bar, activeTheme), {
            signal,
        });
        menuBarEl.addEventListener("b3tty-profile-change", handleProfileChange, { signal });
        menuBarEl.addEventListener("b3tty-open-theme-selector", actions.openThemePicker, { signal });
        menuBarEl.addEventListener("b3tty-open-theme-editor", actions.openThemeEditor, { signal });
        menuBarEl.addEventListener("b3tty-open-profile-editor", actions.openProfileEditor, { signal });
        menuBarEl.addEventListener("b3tty-open-settings-editor", actions.openSettings, { signal });
        menuBarEl.addEventListener("b3tty-open-about-dialog", actions.openAbout, { signal });
        menuBarEl.addEventListener("b3tty-new-persistent-session", actions.newPersistentSession, { signal });
        menuBarEl.addEventListener("b3tty-new-quick-session", actions.newQuickSession, { signal });
        menuBarEl.addEventListener("b3tty-open-session-manager", () => actions.openSessionManager?.(), { signal });
    }

    if (palette) {
        // Rebuilt on every open so themes and profiles added since page load are listed.
        let paletteCommands: RunnableCommand[] = [];
        const openPalette = () => {
            paletteCommands = buildPaletteCommands(config, actions);
            const ids = new Set(paletteCommands.map((c) => c.id));
            palette.open(
                paletteCommands,
                loadRecentCommandIds(pageStorage()).filter((id) => ids.has(id))
            );
        };

        term.attachCustomKeyEventHandler((e) => {
            if (!isCommandPaletteShortcut(e)) return true;
            if (e.type === "keydown" && !signal.aborted) openPalette();
            e.preventDefault();
            return false;
        });

        palette.addEventListener(
            "b3tty-command-run",
            (e) => {
                const { id } = (e as CustomEvent<{ id: string }>).detail;
                const command = paletteCommands.find((c) => c.id === id);
                if (!command) return;
                recordRecentCommandId(pageStorage(), id);
                command.run();
                // Commands that open an overlay leave focus with it; the rest
                // (switching theme, opening a profile tab) return it to the terminal.
                if (!id.startsWith("open:")) term.focus();
            },
            { signal }
        );
        palette.addEventListener("b3tty-command-cancel", () => term.focus(), { signal });
    }

    term.onResize(({ cols, rows }) => {
        sendResizeMessage(currentSocket, cols, rows);
    });

    if (config.autoResize ?? true) {
        let resizeTimer: ReturnType<typeof setTimeout>;
        window.addEventListener(
            "resize",
            () => {
                clearTimeout(resizeTimer);
                resizeTimer = setTimeout(() => fitAddon!.fit(), 100);
            },
            { signal }
        );
    }
}

if (typeof window !== "undefined") {
    if (window.B3TTY) {
        main(window.B3TTY);
    } else {
        // The first-run setup page (setup.tmpl) loads this same bundle but has no
        // window.B3TTY. Its <b3tty-theme-selector> is defined in the components
        // chunk, which main() would otherwise be the only thing to import.
        void import("./components/index.ts");
    }
}
