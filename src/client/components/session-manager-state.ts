/**
 * State for <b3tty-session-manager> (session-manager.ts), kept free of DOM access so
 * it can be tested under bun test. The component dispatches an action for each user
 * event, server response and sessions broadcast, and renders whatever state comes back.
 *
 * Attach opens a session in a new tab; a session attached in another tab asks first,
 * since attaching takes it over. End asks first, then sends DELETE /sessions/<id>;
 * the row stays, marked as ending, until the sessions broadcast drops it.
 */
import type { SessionInfo, SessionState } from "../types.ts";

/** A question asked in a session's row before acting on it. */
export interface SessionConfirm {
    id: string;
    kind: "take-over" | "end";
}

export interface SessionManagerState {
    /**
     * - closed: not open (also right after Attach, which closes the dialog).
     * - loading: waiting for GET /sessions.
     * - ready: listing sessions.
     * - error: GET /sessions failed (message in error).
     */
    phase: "closed" | "loading" | "ready" | "error";
    /** Bumped by every open, so a list fetched for an earlier open is ignored. */
    openId: number;
    sessions: SessionInfo[];
    /** The session this tab is attached to, or null. */
    current: string | null;
    confirm: SessionConfirm | null;
    /** Sessions whose DELETE was sent, until they leave the list. */
    ending: string[];
    /** Why the list couldn't load, or why the last End failed. */
    error: string | null;
    /** The session Attach was confirmed for: the component opens its tab and closes. */
    attach: string | null;
}

export type SessionManagerAction =
    | { type: "opened"; current: string | null }
    | { type: "loaded"; openId: number; sessions: SessionInfo[] }
    | { type: "loadFailed"; openId: number; message: string }
    /** The sessions broadcast, or a refetch. */
    | { type: "updated"; sessions: SessionInfo[] }
    | { type: "currentChanged"; current: string | null }
    | { type: "attach"; id: string }
    | { type: "end"; id: string }
    | { type: "cancelConfirm" }
    | { type: "endFailed"; id: string; message: string }
    | { type: "closed" };

export const initialSessionManagerState: SessionManagerState = {
    phase: "closed",
    openId: 0,
    sessions: [],
    current: null,
    confirm: null,
    ending: [],
    error: null,
    attach: null,
};

/** States in which a session can only be killed. */
export function isKillOnly(state: SessionState): boolean {
    return state === "not-responding" || state === "needs-old-version";
}

/**
 * Why a session can't be attached from here, or null if it can: it's this tab's,
 * a quick one (which belongs to the tab that opened it), or kill-only.
 */
export function attachBlock(s: SessionInfo, current: string | null): "this-tab" | "quick" | "kill-only" | null {
    if (s.id === current) return "this-tab";
    if (s.mode !== "persistent") return "quick";
    if (isKillOnly(s.state)) return "kill-only";
    return null;
}

/** The row's title: the nickname, else the id. */
export function sessionLabel(s: SessionInfo): string {
    return s.nickname || s.id;
}

/** The row's state, in words. */
export function stateLabel(s: SessionInfo, current: string | null): string {
    switch (s.state) {
        case "attached":
            return s.id === current ? "attached here" : "attached";
        case "detached":
            return "detached";
        case "not-responding":
            return "not responding";
        case "needs-old-version":
            return "older version";
    }
}

/** The row's details line: mode, size and created time (createdLabel, "" when unparseable). */
export function sessionDetails(s: SessionInfo, createdLabel: string): string {
    const parts = [s.mode, `${s.cols}×${s.rows}`];
    if (createdLabel) parts.push(`started ${createdLabel}`);
    return parts.join(" · ");
}

/**
 * Formats a session's RFC 3339 created time for its row: the time alone for today,
 * else the date and time, in the browser's locale. "" when unparseable.
 */
export function formatCreated(iso: string, now: Date = new Date(), locale?: string): string {
    const d = new Date(iso);
    if (Number.isNaN(d.getTime())) return "";
    const time = d.toLocaleTimeString(locale, { hour: "numeric", minute: "2-digit" });
    if (d.toDateString() === now.toDateString()) return time;
    const date = d.toLocaleDateString(locale, {
        month: "short",
        day: "numeric",
        ...(d.getFullYear() !== now.getFullYear() ? { year: "numeric" } : {}),
    });
    return `${date}, ${time}`;
}

/** The confirm question for a row. */
export function confirmMessage(confirm: SessionConfirm, s: SessionInfo, current: string | null): string {
    if (confirm.kind === "take-over") {
        return "This session is attached in another tab. Attaching takes it over, and that tab is told so.";
    }
    const whose = s.id === current ? "This tab's session" : "The session";
    return `${whose} ends, and every program running in it is killed.`;
}

/**
 * Returns the next state. An action that doesn't apply returns the same object:
 * the component uses that to decide whether to send DELETE (end) or open a tab
 * (attach sets `attach`).
 */
export function reduceSessionManager(state: SessionManagerState, action: SessionManagerAction): SessionManagerState {
    switch (action.type) {
        case "opened":
            return {
                ...initialSessionManagerState,
                phase: "loading",
                openId: state.openId + 1,
                current: action.current,
            };
        case "loaded":
            if (state.phase !== "loading" || action.openId !== state.openId) return state;
            return { ...state, phase: "ready", sessions: action.sessions, error: null };
        case "loadFailed":
            if (state.phase !== "loading" || action.openId !== state.openId) return state;
            return { ...state, phase: "error", error: action.message };
        case "updated": {
            if (state.phase === "closed") return state;
            const ids = new Set(action.sessions.map((s) => s.id));
            const confirm = state.confirm && ids.has(state.confirm.id) ? state.confirm : null;
            const ending = state.ending.filter((id) => ids.has(id));
            // A load error is cleared, since the list is now known; an End error stays.
            return {
                ...state,
                phase: "ready",
                sessions: action.sessions,
                confirm,
                ending: ending.length === state.ending.length ? state.ending : ending,
                error: state.phase === "error" ? null : state.error,
            };
        }
        case "currentChanged":
            return action.current === state.current ? state : { ...state, current: action.current };
        case "attach": {
            if (state.phase !== "ready") return state;
            const s = state.sessions.find((x) => x.id === action.id);
            if (!s || attachBlock(s, state.current) || state.ending.includes(s.id)) return state;
            const confirmed = state.confirm?.id === s.id && state.confirm.kind === "take-over";
            if (s.attached && !confirmed) {
                return { ...state, confirm: { id: s.id, kind: "take-over" }, error: null };
            }
            return { ...state, phase: "closed", confirm: null, attach: s.id };
        }
        case "end": {
            if (state.phase !== "ready" || state.ending.includes(action.id)) return state;
            if (!state.sessions.some((x) => x.id === action.id)) return state;
            if (state.confirm?.id === action.id && state.confirm.kind === "end") {
                return { ...state, confirm: null, ending: [...state.ending, action.id], error: null };
            }
            return { ...state, confirm: { id: action.id, kind: "end" }, error: null };
        }
        case "cancelConfirm":
            return state.confirm ? { ...state, confirm: null } : state;
        case "endFailed":
            if (!state.ending.includes(action.id)) return state;
            return { ...state, ending: state.ending.filter((id) => id !== action.id), error: action.message };
        case "closed":
            return state.phase === "closed" && state.attach === null
                ? state
                : { ...state, phase: "closed", confirm: null, attach: null };
    }
}
