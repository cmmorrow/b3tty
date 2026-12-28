/**
 * The tab's connection to its session, kept free of DOM access so it can be
 * tested under bun test: the state machine (connectionReducer) and the pure
 * helpers terminal.ts uses around it (the session URL, the reconnect schedule,
 * the replay's alternate screen, the resize nudge, the tab title).
 *
 * A tab whose URL names no session opens whatever the server's default-session
 * setting says. A quick one connects once: its WebSocket closing ends it, as it
 * always has. A persistent one, like a tab opened with ?session=, is a persistent
 * tab from its first attach. A persistent tab reconnects on its own after an
 * unexpected drop, but never takes the session back from a tab that attached to it
 * meanwhile (isReconnect): like any take-over, that waits for the user's Re-attach.
 */
import type { SessionInfo } from "./types.ts";

/**
 * - connecting: a WebSocket is opening (the first one, a retry, or a Re-attach).
 * - attached: the server said "attached".
 * - reconnecting: a persistent tab's WebSocket dropped; a retry is scheduled.
 * - taken-over: another tab attached to the session. Only Re-attach leaves it.
 * - ended: the shell exited (exitCode, -1 for a signal).
 * - unavailable: the server is up, but the session has ended or the tab's link to it
 *   isn't valid, so there is nothing to retry.
 * - disconnected: a persistent tab gave up reconnecting. Re-attach tries again.
 * - closed: a quick tab's WebSocket closed without an exit code.
 */
export type ConnectionPhase =
    "connecting" | "attached" | "reconnecting" | "taken-over" | "unavailable" | "ended" | "disconnected" | "closed";

export interface ConnectionState {
    phase: ConnectionPhase;
    persistent: boolean;
    /** The session as the URL named it until the first attach, then its id. */
    session: string;
    /** "" when the session has no nickname, or before the first attach. */
    nickname: string;
    /** Failed connection attempts since the last attach (0 while attached). */
    attempt: number;
    /** The server told this tab it lost the session's host, since the last attach. */
    hostLost: boolean;
    /** The shell's exit code once ended. */
    exitCode: number | null;
    /** Whether a quick tab's WebSocket closed cleanly (phase closed). */
    clean: boolean;
}

export type ConnectionAction =
    | { type: "attached"; session?: SessionInfo }
    | { type: "taken-over" }
    | { type: "unavailable" }
    | { type: "exited"; code: number }
    | { type: "host-lost" }
    | { type: "socket-closed"; clean: boolean }
    /** The scheduled retry is due. */
    | { type: "retry" }
    /** The user clicked Re-attach. */
    | { type: "reattach" }
    | { type: "sessions"; sessions: SessionInfo[] };

/** Reconnect attempts before a persistent tab gives up (about a minute and a half). */
export const MAX_RECONNECT_ATTEMPTS = 10;

export function initialConnectionState(session: string | null): ConnectionState {
    return {
        phase: "connecting",
        persistent: session !== null,
        session: session ?? "",
        nickname: "",
        attempt: 0,
        hostLost: false,
        exitCode: null,
        clean: false,
    };
}

/** Phases in which the tab still has, or is getting, a WebSocket. */
function live(phase: ConnectionPhase): boolean {
    return phase === "connecting" || phase === "attached" || phase === "reconnecting";
}

/**
 * Returns the next state, or the same object for an action that doesn't apply
 * in the current phase (terminal.ts acts only on a change).
 */
export function connectionReducer(state: ConnectionState, action: ConnectionAction): ConnectionState {
    switch (action.type) {
        case "attached": {
            if (state.phase !== "connecting") return state;
            const s = action.session;
            // A tab that named no session becomes persistent when the server opened
            // or re-attached a persistent one for it (default-session: new or auto).
            const persistent = state.persistent || s?.mode === "persistent";
            return {
                ...state,
                phase: "attached",
                persistent,
                session: persistent && s ? s.id : state.session,
                nickname: s ? s.nickname : state.nickname,
                attempt: 0,
                hostLost: false,
            };
        }
        case "taken-over":
            // While connecting, it answers a reconnect: another tab got there first.
            return state.phase === "attached" || state.phase === "connecting"
                ? { ...state, phase: "taken-over" }
                : state;
        case "unavailable":
            return state.phase === "connecting" ? { ...state, phase: "unavailable" } : state;
        case "exited":
            return live(state.phase) ? { ...state, phase: "ended", exitCode: action.code } : state;
        case "host-lost":
            return state.persistent && state.phase === "attached" ? { ...state, hostLost: true } : state;
        case "socket-closed": {
            if (state.phase !== "connecting" && state.phase !== "attached") return state;
            if (!state.persistent) return { ...state, phase: "closed", clean: action.clean };
            const attempt = state.attempt + 1;
            if (attempt > MAX_RECONNECT_ATTEMPTS) return { ...state, phase: "disconnected", attempt };
            return { ...state, phase: "reconnecting", attempt };
        }
        case "retry":
            return state.phase === "reconnecting" ? { ...state, phase: "connecting" } : state;
        case "reattach":
            return state.phase === "taken-over" || state.phase === "disconnected"
                ? { ...state, phase: "connecting", attempt: 0, hostLost: false }
                : state;
        case "sessions": {
            if (!state.persistent) return state;
            const mine = action.sessions.find((s) => s.id === state.session);
            return mine && mine.nickname !== state.nickname ? { ...state, nickname: mine.nickname } : state;
        }
    }
}

/**
 * The delay before reconnect attempt `attempt` (1-based): 500 ms, doubling,
 * capped at 15 s.
 */
export function reconnectDelay(attempt: number): number {
    return Math.min(500 * 2 ** Math.max(0, attempt - 1), 15_000);
}

/**
 * Whether the connection being opened is the tab retrying on its own, rather than a
 * page load, Re-attach or Retry, which may take the session over from another tab.
 */
export function isReconnect(state: ConnectionState): boolean {
    return state.persistent && state.phase === "connecting" && state.attempt > 0;
}

/** The session and token a persistent tab's URL carries, or null for a quick tab. */
export function parseSessionParams(search: string): { session: string; token: string | null } | null {
    const params = new URLSearchParams(search);
    const session = params.get("session");
    return session ? { session, token: params.get("token") } : null;
}

/**
 * The page's query string with session set to the session's id, so a reload or
 * bookmark re-attaches to it even after a rename. token, when given (the session's
 * own token, for a tab that authenticated with the run token), replaces the page's token:
 * the run token it was opened with changes on every restart. Every other parameter
 * is kept. Returns "" (no query) for no parameters.
 */
export function sessionSearch(search: string, id: string, token?: string): string {
    const params = new URLSearchParams(search);
    params.set("session", id);
    if (token) params.set("token", token);
    const query = params.toString();
    return query ? `?${query}` : "";
}

/**
 * The tab title: the session's nickname when it has one, else the page's own
 * title (its profile's, or "b3tty").
 */
export function sessionTitle(nickname: string, fallback: string): string {
    return nickname || fallback;
}

/**
 * The size to resize to and back after attaching, which makes full-screen programs
 * redraw (they ignore a resize to the size they already have): one row fewer, or
 * one more for a single-row terminal.
 */
export function nudgedSize(cols: number, rows: number): { cols: number; rows: number } {
    return { cols, rows: rows > 1 ? rows - 1 : rows + 1 };
}

/** ESC [ ? (1049|1047|47) (h|l): the alternate screen on or off. */
const ALT_SCREEN_TOGGLE = /\x1b\[\?(?:1049|1047|47)([hl])/;

/**
 * Whether the replay starts in the alternate screen, so the tab turns it on before
 * drawing it. altScreenAtEnd is the server's word on how the replay leaves it. The
 * replay's first toggle settles it: one that turns the screen off means it was on
 * at the start; one that turns it on means it was off. With no toggle the state at
 * the start is the state at the end.
 */
export function replayStartsInAltScreen(replay: string, altScreenAtEnd: boolean): boolean {
    const m = ALT_SCREEN_TOGGLE.exec(replay);
    return m ? m[1] === "l" : altScreenAtEnd;
}

/**
 * What the tab shows for a phase:
 * - badge: an unobtrusive status line while reconnecting (null to hide it).
 * - dialog: a message with an optional action button (null for none).
 */
export interface ConnectionView {
    badge: string | null;
    /** dismissable false leaves out OK, so the action is the only way out. */
    dialog: { message: string; action?: string; dismissable?: boolean } | null;
}

/**
 * What render() does to the shared <b3tty-dialog> when the phase may have changed:
 * show the view's dialog, hide the one it showed itself, or nothing. Only a phase
 * change acts, so a later render (a rename) can't bring back a dialog the user
 * dismissed. A phase with no dialog hides one only when the connection showed it
 * (connectionDialogOpen): the dialog is shared, and a reconnecting tab changes phase
 * on every attempt, which must not close a message someone else showed (a session
 * command's error) before it can be read.
 */
export type ConnectionDialogStep =
    { kind: "show"; message: string; action?: string; dismissable?: boolean } | { kind: "hide" } | null;

export function connectionDialogStep(
    view: ConnectionView,
    phaseChanged: boolean,
    connectionDialogOpen: boolean
): ConnectionDialogStep {
    if (!phaseChanged) return null;
    if (view.dialog) return { kind: "show", ...view.dialog };
    return connectionDialogOpen ? { kind: "hide" } : null;
}

/** The ended dialog's message for an exit code (-1 for a signal). */
export function exitMessage(code: number | null): string {
    if (code === null) return "Session ended";
    if (code === -1) return "Session ended (killed by a signal)";
    return `Session ended (exit code ${code})`;
}

/**
 * Whether keyboard input can reach a session: attached, or opening the first
 * WebSocket of a connection (page load, Re-attach, Retry). Not while reconnecting
 * or in a dead phase, where terminal.ts makes the terminal look inactive.
 */
export function acceptsInput(state: ConnectionState): boolean {
    return state.phase === "attached" || (state.phase === "connecting" && state.attempt === 0);
}

export function connectionView(state: ConnectionState): ConnectionView {
    switch (state.phase) {
        case "reconnecting":
        case "connecting":
            if (state.attempt === 0) return { badge: null, dialog: null };
            return {
                badge: state.hostLost
                    ? `Lost the session host · reconnecting (attempt ${state.attempt})…`
                    : `Reconnecting (attempt ${state.attempt})…`,
                dialog: null,
            };
        case "taken-over":
            return {
                badge: null,
                // No OK: closing it would leave a tab that looks live but isn't.
                dialog: {
                    message: "This session was taken over by another tab.",
                    action: "Re-attach",
                    dismissable: false,
                },
            };
        case "unavailable":
            return {
                badge: null,
                dialog: { message: "This session has ended, or its link is no longer valid." },
            };
        case "ended":
            return { badge: null, dialog: { message: exitMessage(state.exitCode) } };
        case "disconnected":
            return {
                badge: null,
                dialog: {
                    message: state.hostLost
                        ? "Lost the connection to the session's host. It may have stopped responding."
                        : "Couldn't reconnect. The server may be down.",
                    action: "Retry",
                    dismissable: false,
                },
            };
        case "closed":
            return { badge: null, dialog: state.clean ? null : { message: "Connection closed" } };
        case "attached":
            return { badge: null, dialog: null };
    }
}
