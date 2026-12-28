import { describe, expect, it } from "bun:test";
import {
    MAX_RECONNECT_ATTEMPTS,
    acceptsInput,
    connectionReducer,
    connectionView,
    connectionDialogStep,
    exitMessage,
    initialConnectionState,
    isReconnect,
    nudgedSize,
    parseSessionParams,
    reconnectDelay,
    replayStartsInAltScreen,
    sessionSearch,
    sessionTitle,
    type ConnectionAction,
    type ConnectionState,
} from "./connection-state.ts";
import type { SessionInfo } from "./types.ts";

const info = (over: Partial<SessionInfo> = {}): SessionInfo => ({
    id: "3f9a0c12",
    nickname: "",
    mode: "persistent",
    profile: "default",
    state: "attached",
    attached: true,
    createdAt: "2026-11-29T10:00:00Z",
    cols: 80,
    rows: 24,
    ...over,
});

const run = (state: ConnectionState, ...actions: ConnectionAction[]) => actions.reduce(connectionReducer, state);

const quick = () => initialConnectionState(null);
const persistent = (name = "work") => initialConnectionState(name);

describe("initialConnectionState", () => {
    it("is persistent only when the URL names a session", () => {
        expect(quick()).toMatchObject({ phase: "connecting", persistent: false });
        expect(persistent()).toMatchObject({ phase: "connecting", persistent: true, session: "work" });
    });
});

describe("connectionReducer: quick tab", () => {
    it("attaches, then ends with its exit code", () => {
        const s = run(quick(), { type: "attached", session: info({ mode: "quick" }) }, { type: "exited", code: 3 });
        expect(s).toMatchObject({ phase: "ended", exitCode: 3 });
    });

    it("never reconnects: a close is final", () => {
        const s = run(quick(), { type: "attached" }, { type: "socket-closed", clean: false });
        expect(s).toMatchObject({ phase: "closed", clean: false });
        expect(connectionReducer(s, { type: "retry" })).toBe(s);
        expect(connectionReducer(s, { type: "reattach" })).toBe(s);
    });

    it("ignores the close that follows the exit", () => {
        const ended = run(quick(), { type: "attached" }, { type: "exited", code: 0 });
        expect(connectionReducer(ended, { type: "socket-closed", clean: true })).toBe(ended);
    });

    it("ignores the sessions broadcast and host-lost", () => {
        const s = run(quick(), { type: "attached", session: info({ mode: "quick" }) });
        expect(connectionReducer(s, { type: "sessions", sessions: [info({ nickname: "x" })] })).toBe(s);
        expect(connectionReducer(s, { type: "host-lost" })).toBe(s);
    });
});

describe("connectionReducer: a tab that names no session", () => {
    it("becomes persistent when the server opened a persistent session for it", () => {
        const s = run(quick(), { type: "attached", session: info({ nickname: "" }) });
        expect(s).toMatchObject({ phase: "attached", persistent: true, session: "3f9a0c12" });
        expect(run(s, { type: "socket-closed", clean: false })).toMatchObject({ phase: "reconnecting", attempt: 1 });
    });

    it("stays quick for a quick session", () => {
        const s = run(quick(), { type: "attached", session: info({ mode: "quick" }) });
        expect(s).toMatchObject({ phase: "attached", persistent: false, session: "" });
    });
});

describe("connectionReducer: persistent tab", () => {
    it("tracks the session by id once attached, whatever name the URL used", () => {
        const s = run(persistent("work"), { type: "attached", session: info({ nickname: "work" }) });
        expect(s).toMatchObject({ phase: "attached", session: "3f9a0c12", nickname: "work", attempt: 0 });
    });

    it("follows a rename made in another tab", () => {
        const s = run(persistent(), { type: "attached", session: info({ nickname: "work" }) });
        const renamed = connectionReducer(s, {
            type: "sessions",
            sessions: [info({ id: "00000000", nickname: "other" }), info({ nickname: "play" })],
        });
        expect(renamed.nickname).toBe("play");
        expect(renamed.session).toBe("3f9a0c12");
        expect(connectionReducer(renamed, { type: "sessions", sessions: [info({ nickname: "play" })] })).toBe(renamed);
        expect(connectionReducer(renamed, { type: "sessions", sessions: [] })).toBe(renamed);
    });

    it("reconnects after an unexpected drop, backing off, and resets on attach", () => {
        let s = run(persistent(), { type: "attached", session: info() }, { type: "socket-closed", clean: false });
        expect(s).toMatchObject({ phase: "reconnecting", attempt: 1 });
        s = run(s, { type: "retry" });
        expect(s.phase).toBe("connecting");
        s = run(s, { type: "socket-closed", clean: false });
        expect(s).toMatchObject({ phase: "reconnecting", attempt: 2 });
        s = run(s, { type: "retry" }, { type: "attached", session: info() });
        expect(s).toMatchObject({ phase: "attached", attempt: 0 });
    });

    it("retries when the first connection fails too", () => {
        expect(run(persistent(), { type: "socket-closed", clean: false })).toMatchObject({
            phase: "reconnecting",
            attempt: 1,
        });
    });

    it("gives up after MAX_RECONNECT_ATTEMPTS, until Retry", () => {
        let s = run(persistent(), { type: "attached", session: info() });
        for (let i = 0; i < MAX_RECONNECT_ATTEMPTS; i++) {
            s = run(s, { type: "socket-closed", clean: false });
            expect(s.phase).toBe("reconnecting");
            s = run(s, { type: "retry" });
        }
        s = run(s, { type: "socket-closed", clean: false });
        expect(s.phase).toBe("disconnected");
        expect(connectionReducer(s, { type: "retry" })).toBe(s);
        expect(run(s, { type: "reattach" })).toMatchObject({ phase: "connecting", attempt: 0 });
    });

    it("never reconnects on its own after a take-over", () => {
        const s = run(persistent(), { type: "attached", session: info() }, { type: "taken-over" });
        expect(s.phase).toBe("taken-over");
        expect(connectionReducer(s, { type: "socket-closed", clean: true })).toBe(s);
        expect(connectionReducer(s, { type: "retry" })).toBe(s);
        expect(run(s, { type: "reattach" })).toMatchObject({ phase: "connecting", attempt: 0 });
    });

    it("stops when a reconnect finds another tab attached", () => {
        const retrying = run(
            persistent(),
            { type: "attached", session: info() },
            { type: "socket-closed", clean: false },
            { type: "retry" }
        );
        const s = run(retrying, { type: "taken-over" });
        expect(s.phase).toBe("taken-over");
        expect(connectionReducer(s, { type: "socket-closed", clean: true })).toBe(s);
        expect(connectionView(s).dialog).toMatchObject({ action: "Re-attach" });
    });

    it("stops for good when the session is unavailable, on a page load or a reconnect", () => {
        const retrying = run(
            persistent(),
            { type: "attached", session: info() },
            { type: "socket-closed", clean: false },
            { type: "retry" }
        );
        for (const start of [persistent(), retrying]) {
            const s = run(start, { type: "unavailable" });
            expect(s.phase).toBe("unavailable");
            expect(acceptsInput(s)).toBe(false);
            expect(connectionView(s)).toEqual({
                badge: null,
                dialog: { message: "This session has ended, or its link is no longer valid." },
            });
            for (const a of [
                { type: "socket-closed", clean: true },
                { type: "retry" },
                { type: "reattach" },
            ] as ConnectionAction[]) {
                expect(connectionReducer(s, a)).toBe(s);
            }
        }
    });

    it("tells its own retries from a page load, Re-attach and Retry", () => {
        expect(isReconnect(persistent())).toBe(false);
        const retrying = run(
            persistent(),
            { type: "attached", session: info() },
            { type: "socket-closed", clean: false },
            { type: "retry" }
        );
        expect(isReconnect(retrying)).toBe(true);
        expect(isReconnect(run(retrying, { type: "taken-over" }, { type: "reattach" }))).toBe(false);
        const gaveUp: ConnectionState = { ...retrying, phase: "disconnected" };
        expect(isReconnect(run(gaveUp, { type: "reattach" }))).toBe(false);
    });

    it("remembers a lost host while reconnecting, and forgets it on attach", () => {
        let s = run(
            persistent(),
            { type: "attached", session: info() },
            { type: "host-lost" },
            { type: "socket-closed", clean: true }
        );
        expect(s).toMatchObject({ phase: "reconnecting", attempt: 1, hostLost: true });
        s = run(s, { type: "retry" }, { type: "attached", session: info() });
        expect(s.hostLost).toBe(false);
    });

    it("ends on exit, and nothing reopens it", () => {
        const s = run(persistent(), { type: "attached", session: info() }, { type: "exited", code: -1 });
        expect(s).toMatchObject({ phase: "ended", exitCode: -1 });
        for (const a of [
            { type: "socket-closed", clean: true },
            { type: "retry" },
            { type: "reattach" },
            { type: "attached" },
            { type: "taken-over" },
        ] as ConnectionAction[]) {
            expect(connectionReducer(s, a)).toBe(s);
        }
    });

    it("ignores an attached that isn't answering a connection", () => {
        const s = run(persistent(), { type: "attached", session: info() });
        expect(connectionReducer(s, { type: "attached", session: info() })).toBe(s);
    });
});

describe("connectionView", () => {
    it("shows nothing while attached or on the first connection", () => {
        expect(connectionView(persistent())).toEqual({ badge: null, dialog: null });
        expect(connectionView(run(persistent(), { type: "attached" }))).toEqual({ badge: null, dialog: null });
    });

    it("shows a badge while reconnecting, through the retry itself", () => {
        const s = run(persistent(), { type: "attached" }, { type: "socket-closed", clean: false });
        expect(connectionView(s).badge).toContain("Reconnecting");
        expect(connectionView(run(s, { type: "retry" })).badge).toContain("Reconnecting");
        const lost = run(
            persistent(),
            { type: "attached" },
            { type: "host-lost" },
            { type: "socket-closed", clean: true }
        );
        expect(connectionView(lost).badge).toContain("Lost the session host");
    });

    it("offers Re-attach after a take-over and Retry after giving up", () => {
        const taken = run(persistent(), { type: "attached" }, { type: "taken-over" });
        expect(connectionView(taken).dialog).toMatchObject({ action: "Re-attach", dismissable: false });
        expect(connectionView(taken).dialog?.message).toContain("taken over by another tab");
        const gaveUp: ConnectionState = { ...persistent(), phase: "disconnected" };
        expect(connectionView(gaveUp).dialog).toMatchObject({ action: "Retry", dismissable: false });
        expect(connectionView({ ...gaveUp, hostLost: true }).dialog?.message).toContain("host");
    });

    it("shows the exit code when the session ends, with no action", () => {
        const ended = run(quick(), { type: "attached" }, { type: "exited", code: 2 });
        expect(connectionView(ended).dialog).toEqual({ message: "Session ended (exit code 2)" });
    });

    it("keeps today's Connection closed dialog for a quick tab's unclean close only", () => {
        expect(connectionView({ ...quick(), phase: "closed", clean: false }).dialog).toEqual({
            message: "Connection closed",
        });
        expect(connectionView({ ...quick(), phase: "closed", clean: true }).dialog).toBeNull();
    });
});

describe("exitMessage", () => {
    it("describes a code, a signal, and an unknown code", () => {
        expect(exitMessage(0)).toBe("Session ended (exit code 0)");
        expect(exitMessage(-1)).toBe("Session ended (killed by a signal)");
        expect(exitMessage(null)).toBe("Session ended");
    });
});

describe("reconnectDelay", () => {
    it("starts at 500 ms and doubles", () => {
        expect([1, 2, 3, 4, 5].map(reconnectDelay)).toEqual([500, 1000, 2000, 4000, 8000]);
    });

    it("is capped at 15 s", () => {
        expect(reconnectDelay(6)).toBe(15_000);
        expect(reconnectDelay(MAX_RECONNECT_ATTEMPTS)).toBe(15_000);
    });

    it("treats attempt 0 like attempt 1", () => {
        expect(reconnectDelay(0)).toBe(500);
    });
});

describe("parseSessionParams", () => {
    it("returns null for a quick tab", () => {
        expect(parseSessionParams("")).toBeNull();
        expect(parseSessionParams("?token=abc&profile=x")).toBeNull();
        expect(parseSessionParams("?session=")).toBeNull();
    });

    it("returns the session and its token", () => {
        expect(parseSessionParams("?session=work&token=tok")).toEqual({ session: "work", token: "tok" });
        expect(parseSessionParams("?session=3f9a0c12")).toEqual({ session: "3f9a0c12", token: null });
    });
});

describe("sessionSearch", () => {
    it("names the session by id and keeps every other parameter", () => {
        expect(sessionSearch("?session=work&token=tok&profile=p", "3f9a0c12")).toBe(
            "?session=3f9a0c12&token=tok&profile=p"
        );
    });

    it("replaces the page's token with the session's own when given", () => {
        expect(sessionSearch("?token=run", "3f9a0c12", "own")).toBe("?token=own&session=3f9a0c12");
        expect(sessionSearch("?token=run", "3f9a0c12")).toBe("?token=run&session=3f9a0c12");
    });

    it("adds the session to a query without one", () => {
        expect(sessionSearch("", "3f9a0c12")).toBe("?session=3f9a0c12");
    });

    it("round-trips through parseSessionParams", () => {
        expect(parseSessionParams(sessionSearch("?session=a%20b&token=t%2B", "3f9a0c12"))).toEqual({
            session: "3f9a0c12",
            token: "t+",
        });
    });
});

describe("sessionTitle", () => {
    it("is the nickname, else the fallback", () => {
        expect(sessionTitle("work", "b3tty")).toBe("work");
        expect(sessionTitle("", "b3tty")).toBe("b3tty");
    });
});

describe("nudgedSize", () => {
    it("takes one row off, or adds one to a single row", () => {
        expect(nudgedSize(80, 24)).toEqual({ cols: 80, rows: 23 });
        expect(nudgedSize(80, 1)).toEqual({ cols: 80, rows: 2 });
    });
});

describe("replayStartsInAltScreen", () => {
    it("uses the server's flag when the replay has no toggle", () => {
        expect(replayStartsInAltScreen("hello", true)).toBe(true);
        expect(replayStartsInAltScreen("hello", false)).toBe(false);
        expect(replayStartsInAltScreen("", false)).toBe(false);
    });

    it("is off when the replay turns it on first", () => {
        expect(replayStartsInAltScreen("$ vim\r\n\x1b[?1049hfile", true)).toBe(false);
        expect(replayStartsInAltScreen("\x1b[?47h\x1b[?47l", false)).toBe(false);
    });

    it("is on when the replay turns it off first", () => {
        expect(replayStartsInAltScreen("~\r\n~\x1b[?1049l$ ", false)).toBe(true);
        expect(replayStartsInAltScreen("\x1b[?1047l\x1b[?1049h", true)).toBe(true);
    });

    it("ignores other private modes", () => {
        expect(replayStartsInAltScreen("\x1b[?25l\x1b[?2004h", true)).toBe(true);
    });
});

describe("acceptsInput", () => {
    it("is true while attached and while opening a connection's first WebSocket", () => {
        expect(acceptsInput(persistent())).toBe(true);
        expect(acceptsInput(run(persistent(), { type: "attached" }))).toBe(true);
        const taken = run(persistent(), { type: "attached" }, { type: "taken-over" });
        expect(acceptsInput(run(taken, { type: "reattach" }))).toBe(true);
    });

    it("is false while taken over, reconnecting, given up or ended", () => {
        const attached = run(persistent(), { type: "attached" });
        expect(acceptsInput(run(attached, { type: "taken-over" }))).toBe(false);
        const dropped = run(attached, { type: "socket-closed", clean: false });
        expect(acceptsInput(dropped)).toBe(false);
        expect(acceptsInput(run(dropped, { type: "retry" }))).toBe(false);
        expect(acceptsInput({ ...attached, phase: "disconnected" })).toBe(false);
        expect(acceptsInput(run(attached, { type: "exited", code: 0 }))).toBe(false);
        expect(acceptsInput(run(initialConnectionState(null), { type: "socket-closed", clean: true }))).toBe(false);
    });
});

describe("connectionDialogStep", () => {
    const none = { badge: null, dialog: null };
    const takenOver = { badge: null, dialog: { message: "taken over", action: "Re-attach" } };

    it("does nothing while the phase stays the same", () => {
        expect(connectionDialogStep(takenOver, false, false)).toBeNull();
        expect(connectionDialogStep(none, false, true)).toBeNull();
    });

    it("shows the view's dialog on a phase change", () => {
        expect(connectionDialogStep(takenOver, true, false)).toEqual({
            kind: "show",
            message: "taken over",
            action: "Re-attach",
        });
    });

    it("hides a dialog the connection showed when the new phase has none", () => {
        expect(connectionDialogStep(none, true, true)).toEqual({ kind: "hide" });
    });

    it("leaves another dialog (a session command's error) up across reconnect attempts", () => {
        // reconnecting -> connecting -> reconnecting, none with a dialog of its own.
        expect(connectionDialogStep(none, true, false)).toBeNull();
        expect(connectionDialogStep(none, true, false)).toBeNull();
    });
});
