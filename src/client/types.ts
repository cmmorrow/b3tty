interface ThemeConfigBase {
    foreground?: string;
    background?: string;
    cursor?: string;
    cursorAccent?: string;
    black?: string;
    brightBlack?: string;
    red?: string;
    brightRed?: string;
    green?: string;
    brightGreen?: string;
    yellow?: string;
    brightYellow?: string;
    blue?: string;
    brightBlue?: string;
    magenta?: string;
    brightMagenta?: string;
    cyan?: string;
    brightCyan?: string;
    white?: string;
    brightWhite?: string;
    selectionForeground?: string;
    selectionBackground?: string;
    /** Server-side file path of the theme's background image. */
    backgroundImage?: string;
    /**
     * 0–100: how strongly the theme background tints the background image
     * (alpha = value / 100, so higher is fainter). Absent means
     * DEFAULT_BACKGROUND_IMAGE_TRANSPARENCY.
     */
    backgroundImageTransparency?: number;
}

export interface ThemeConfig extends ThemeConfigBase {
    [key: string]: string | number | undefined;
}

/** Background image transparency used when a theme doesn't set one (alpha 0.5). */
export const DEFAULT_BACKGROUND_IMAGE_TRANSPARENCY = 50;

export interface TermConfig {
    tls: boolean;
    uri: string;
    port: number;
    fontSize: number;
    fontFamily: string;
    autoResize?: boolean;
    /** Show the font's ligatures, when it has any. Absent means off. */
    ligatures?: boolean;
    /** Draw ░▒▓ as translucent blocks instead of the font's glyphs. Absent means off. */
    translucentShades?: boolean;
    rows: number;
    columns: number;
    theme: ThemeConfig;
    debug?: boolean;
    backgroundImage?: boolean;
    /** The Themes menu, in menu order. */
    themeNames?: string[];
    /** Every theme of every source, sorted by name. */
    themes?: ThemeEntry[];
    profileNames?: string[];
    activeTheme?: string;
    showMenubar?: string;
}

/** Where a theme comes from: built into b3tty, installed from a package, or the user's own. */
export type ThemeSource = "builtin" | "installed" | "user";

/**
 * One theme as the server describes it (ThemeEntry in src/theme_catalog.go). author,
 * themeVersion, and repo are set only for installed themes; repo was validated as an
 * https URL on import. modified marks an installed theme whose package changed since
 * it was installed. Only user themes can be edited or exported.
 */
export interface ThemeEntry {
    name: string;
    source: ThemeSource;
    inMenu: boolean;
    author?: string;
    themeVersion?: string;
    repo?: string;
    modified?: boolean;
}

/**
 * The theme lists the server pushes to every session in a "themes" control message
 * when themes are added or removed (see broadcastThemeLists), and returns from the
 * endpoints that change them, with the same meaning as the TermConfig fields of the
 * same names.
 */
export interface ThemeLists {
    themeNames: string[];
    themes: ThemeEntry[];
}

export interface ThemeActivateResponse extends ThemeConfigBase {
    hasBackgroundImage: boolean;
    themeNames?: string[];
    themes?: ThemeEntry[];
}

/** Response of POST /import-theme. */
export interface ImportThemeResponse extends ThemeLists {
    name: string;
    theme: ThemeActivateResponse;
    upgraded: boolean;
    unchanged: boolean;
}

/** Runtime type guard for ThemeLists, and so for the delete-theme and reload-themes responses. */
export function isThemeLists(val: unknown): val is ThemeLists {
    if (typeof val !== "object" || val === null) return false;
    const r = val as Record<string, unknown>;
    return Array.isArray(r["themeNames"]) && Array.isArray(r["themes"]);
}

/** Runtime type guard for ImportThemeResponse. */
export function isImportThemeResponse(val: unknown): val is ImportThemeResponse {
    if (!isThemeLists(val)) return false;
    const r = val as unknown as Record<string, unknown>;
    return typeof r["name"] === "string" && isThemeActivateResponse(r["theme"]);
}

/**
 * Runtime type guard for ThemeActivateResponse. Validates the minimum required shape
 * of a parsed JSON response before it is used as a ThemeActivateResponse.
 */
export function isThemeActivateResponse(val: unknown): val is ThemeActivateResponse {
    return (
        typeof val === "object" &&
        val !== null &&
        typeof (val as Record<string, unknown>)["hasBackgroundImage"] === "boolean"
    );
}

export interface ProfileConfig {
    shell: string;
    workingDirectory: string;
    title: string;
    root: string;
    commands: string[];
}

export interface EditProfileResponse {
    profileNames: string[];
}

export function isEditProfileResponse(val: unknown): val is EditProfileResponse {
    return typeof val === "object" && val !== null && Array.isArray((val as Record<string, unknown>)["profileNames"]);
}

/**
 * Information recorded in an exported .b3theme package's manifest
 * (ThemeMetadata in src/theme_package.go). Every field is required; the server
 * trims them, repo must be an https URL, and themeVersion is free-form. The
 * server saves them with the theme after each export, and GET /theme-package
 * returns them (or {} for a theme never exported) to fill in the next one.
 */
export interface ThemeMetadata {
    repo: string;
    author: string;
    description: string;
    themeVersion: string;
}

/** Response of POST /export-theme: the path the .b3theme package was written to. */
export interface ExportThemeResponse {
    path: string;
}

export function isExportThemeResponse(val: unknown): val is ExportThemeResponse {
    return typeof val === "object" && val !== null && typeof (val as Record<string, unknown>)["path"] === "string";
}

export interface ClientConfig {
    fontFamily: string;
    fontSize: number;
    rows: number;
    columns: number;
}

export interface SocketLike {
    readyState: number;
    send(data: string): void;
}

export interface BellElementLike {
    style: { display: string };
}

export interface TerminalLike {
    _initialized?: boolean;
    write(data: string, callback?: () => void): void;
    writeln(data: string): void;
    onData(listener: (data: string) => void): void;
    onBell(listener: () => void): void;
}

export interface SocketMessageEvent {
    data: ArrayBuffer | string;
}

export interface Palette {
    bg: string;
    fg: string;
    selBg: string;
    cursor: string;
    normal: string[];
    bright: string[];
}

export interface SettingsServerConfig {
    port: number;
    noAuth: boolean;
    noBrowser: boolean;
    showMenubar: "hover" | "visible" | "disable";
}

export interface TerminalClient {
    fontFamily: string;
    fontSize: number;
    autoResize: boolean;
    rows: number;
    columns: number;
    ligatures: boolean;
    translucentShades: boolean;
    /** What a tab opens when its URL names no session. */
    defaultSession: DefaultSessionMode;
}

export interface SettingsConfig {
    server: SettingsServerConfig;
    terminal: TerminalClient;
}

export function isSettingsConfig(val: unknown): val is SettingsConfig {
    if (typeof val !== "object" || val === null) return false;
    const v = val as Record<string, unknown>;
    return (
        typeof v["server"] === "object" &&
        v["server"] !== null &&
        typeof v["terminal"] === "object" &&
        v["terminal"] !== null
    );
}

declare global {
    interface Window {
        B3TTY?: TermConfig;
    }
}

/**
 * One entry in the command palette. `id` is what the palette reports back when
 * the command is run; `label` is what is shown and searched; `group` is the
 * short category shown at the right of the row (e.g. "Themes").
 */
export interface PaletteCommand {
    id: string;
    label: string;
    group: string;
}

/** How long a session lives: a quick one ends with its tab, a persistent one outlives it. */
export type SessionMode = "quick" | "persistent";

/**
 * The default-session setting: what a tab whose URL names no session opens. quick: a
 * quick session; new: a new persistent session; auto: the most recently detached
 * persistent session no tab is attached to, else a new persistent one.
 */
export type DefaultSessionMode = "quick" | "new" | "auto";

/**
 * A session's state in the session list. not-responding and needs-old-version
 * sessions can only be killed.
 */
export type SessionState = "attached" | "detached" | "not-responding" | "needs-old-version";

const SESSION_MODES: readonly string[] = ["quick", "persistent"];
const SESSION_STATES: readonly string[] = ["attached", "detached", "not-responding", "needs-old-version"];

/** A live session, as GET /sessions and the sessions broadcast describe it. */
export interface SessionInfo {
    id: string;
    /** "" when the session has no nickname. */
    nickname: string;
    mode: SessionMode;
    profile: string;
    state: SessionState;
    /** Whether a tab is attached. */
    attached: boolean;
    /** RFC 3339. */
    createdAt: string;
    cols: number;
    rows: number;
}

/** POST /sessions's response: the new session and its own token, for its URL. */
export interface CreatedSession extends SessionInfo {
    token: string;
}

/** POST /sessions's body. mode defaults to persistent, the only kind the API creates. */
export interface CreateSessionRequest {
    mode?: SessionMode;
    nickname?: string;
    profile?: string;
    cols?: number;
    rows?: number;
}

/** Runtime type guard for SessionInfo. */
export function isSessionInfo(val: unknown): val is SessionInfo {
    if (typeof val !== "object" || val === null) return false;
    const r = val as Record<string, unknown>;
    return (
        typeof r["id"] === "string" &&
        typeof r["nickname"] === "string" &&
        typeof r["mode"] === "string" &&
        SESSION_MODES.includes(r["mode"]) &&
        typeof r["profile"] === "string" &&
        typeof r["state"] === "string" &&
        SESSION_STATES.includes(r["state"]) &&
        typeof r["attached"] === "boolean" &&
        typeof r["createdAt"] === "string" &&
        typeof r["cols"] === "number" &&
        typeof r["rows"] === "number"
    );
}

/** Runtime type guard for a GET /sessions response. */
export function isSessionList(val: unknown): val is SessionInfo[] {
    return Array.isArray(val) && val.every(isSessionInfo);
}

/** Runtime type guard for CreatedSession. */
export function isCreatedSession(val: unknown): val is CreatedSession {
    return isSessionInfo(val) && typeof (val as unknown as Record<string, unknown>)["token"] === "string";
}

/** The { type: "sessions" } broadcast, sent to every tab whenever the session list changes. */
export interface SessionsBroadcast {
    type: "sessions";
    sessions: SessionInfo[];
}

/**
 * The { type: "session" } control message about the tab's own session:
 * - attached: sent before the replay. runToken (persistent sessions) is the current
 *   run token, for REST calls from a tab opened with only its session's token.
 *   altScreen is true when the replay leaves the alternate screen on.
 *   clientId names this connection, for the ?client= of a reconnect.
 * - taken-over: another tab attached, or already had the session when this one tried
 *   to reconnect; the WebSocket closes next. Don't reconnect.
 * - unavailable: the session ended, or this tab's token isn't valid for it. Don't
 *   reconnect.
 * - exited: the shell ended with code (-1 for a signal).
 * - disconnected: the server lost the session's host; it may still be running.
 */
export type SessionControl =
    | {
          type: "session";
          state: "attached";
          session?: SessionInfo;
          runToken?: string;
          /**
           * The persistent session's own token, when this tab authenticated with the
           * run token (opened from the session manager, or default-session created it).
           */
          sessionToken?: string;
          altScreen?: boolean;
          clientId?: string;
      }
    | { type: "session"; state: "taken-over" }
    | { type: "session"; state: "unavailable" }
    | { type: "session"; state: "exited"; code: number }
    | { type: "session"; state: "disconnected" };

/** Runtime type guard for SessionsBroadcast. */
export function isSessionsBroadcast(val: unknown): val is SessionsBroadcast {
    if (typeof val !== "object" || val === null) return false;
    const r = val as Record<string, unknown>;
    return r["type"] === "sessions" && isSessionList(r["sessions"]);
}

/** Runtime type guard for SessionControl. */
export function isSessionControl(val: unknown): val is SessionControl {
    if (typeof val !== "object" || val === null) return false;
    const r = val as Record<string, unknown>;
    if (r["type"] !== "session") return false;
    switch (r["state"]) {
        case "attached":
            return (
                (r["session"] === undefined || isSessionInfo(r["session"])) &&
                (r["runToken"] === undefined || typeof r["runToken"] === "string") &&
                (r["sessionToken"] === undefined || typeof r["sessionToken"] === "string") &&
                (r["altScreen"] === undefined || typeof r["altScreen"] === "boolean") &&
                (r["clientId"] === undefined || typeof r["clientId"] === "string")
            );
        case "taken-over":
        case "unavailable":
        case "disconnected":
            return true;
        case "exited":
            return typeof r["code"] === "number";
        default:
            return false;
    }
}
