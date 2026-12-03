import { describe, expect, test } from "bun:test";
import type { SessionInfo } from "../types.ts";
import {
    attachBlock,
    confirmMessage,
    formatCreated,
    initialSessionManagerState,
    reduceSessionManager,
    sessionDetails,
    sessionLabel,
    stateLabel,
    type SessionManagerAction,
    type SessionManagerState,
} from "./session-manager-state.ts";

function session(id: string, over: Partial<SessionInfo> = {}): SessionInfo {
    return {
        id,
        nickname: "",
        mode: "persistent",
        profile: "default",
        state: "detached",
        attached: false,
        createdAt: "2026-11-28T09:15:00Z",
        cols: 80,
        rows: 24,
        ...over,
    };
}

const MINE = session("aaaa0001", { nickname: "mine", state: "attached", attached: true });
const ELSEWHERE = session("aaaa0002", { nickname: "builder", state: "attached", attached: true });
const DETACHED = session("aaaa0003");
const QUICK = session("aaaa0004", { mode: "quick", state: "attached", attached: true });
const STUCK = session("aaaa0005", { state: "not-responding" });
const OLD = session("aaaa0006", { state: "needs-old-version" });
const ALL = [MINE, ELSEWHERE, DETACHED, QUICK, STUCK, OLD];

function run(...actions: SessionManagerAction[]): SessionManagerState {
    return actions.reduce(reduceSessionManager, initialSessionManagerState);
}

const READY: SessionManagerAction[] = [
    { type: "opened", current: MINE.id },
    { type: "loaded", openId: 1, sessions: ALL },
];

describe("opening and loading", () => {
    test("opened starts loading with a new openId and clears everything else", () => {
        const s = run(...READY, { type: "end", id: DETACHED.id }, { type: "opened", current: null });
        expect(s.phase).toBe("loading");
        expect(s.openId).toBe(2);
        expect(s.sessions).toEqual([]);
        expect(s.confirm).toBeNull();
        expect(s.current).toBeNull();
    });

    test("loaded lists the sessions", () => {
        const s = run(...READY);
        expect(s.phase).toBe("ready");
        expect(s.sessions).toEqual(ALL);
        expect(s.current).toBe(MINE.id);
    });

    test("a list fetched for an earlier open is ignored", () => {
        const before = run({ type: "opened", current: null }, { type: "closed" }, { type: "opened", current: null });
        expect(reduceSessionManager(before, { type: "loaded", openId: 1, sessions: ALL })).toBe(before);
        expect(reduceSessionManager(before, { type: "loadFailed", openId: 1, message: "x" })).toBe(before);
    });

    test("loadFailed shows the reason", () => {
        const s = run({ type: "opened", current: null }, { type: "loadFailed", openId: 1, message: "down" });
        expect(s.phase).toBe("error");
        expect(s.error).toBe("down");
    });

    test("a broadcast while loading or after a failed load lists the sessions", () => {
        const loading = run({ type: "opened", current: null }, { type: "updated", sessions: [DETACHED] });
        expect(loading.phase).toBe("ready");
        expect(loading.sessions).toEqual([DETACHED]);
        const failed = run(
            { type: "opened", current: null },
            { type: "loadFailed", openId: 1, message: "down" },
            { type: "updated", sessions: [DETACHED] }
        );
        expect(failed.phase).toBe("ready");
        expect(failed.error).toBeNull();
    });

    test("a broadcast while closed doesn't apply", () => {
        expect(reduceSessionManager(initialSessionManagerState, { type: "updated", sessions: ALL })).toBe(
            initialSessionManagerState
        );
    });
});

describe("attach", () => {
    test("a detached session attaches at once, closing the dialog", () => {
        const s = run(...READY, { type: "attach", id: DETACHED.id });
        expect(s.phase).toBe("closed");
        expect(s.attach).toBe(DETACHED.id);
    });

    test("a session attached elsewhere asks first, then takes it over", () => {
        const asked = run(...READY, { type: "attach", id: ELSEWHERE.id });
        expect(asked.phase).toBe("ready");
        expect(asked.confirm).toEqual({ id: ELSEWHERE.id, kind: "take-over" });
        expect(asked.attach).toBeNull();
        const done = reduceSessionManager(asked, { type: "attach", id: ELSEWHERE.id });
        expect(done.attach).toBe(ELSEWHERE.id);
        expect(done.phase).toBe("closed");
    });

    test("an End confirm doesn't count as the take-over confirm", () => {
        const s = run(...READY, { type: "end", id: ELSEWHERE.id }, { type: "attach", id: ELSEWHERE.id });
        expect(s.confirm).toEqual({ id: ELSEWHERE.id, kind: "take-over" });
        expect(s.attach).toBeNull();
    });

    test("this tab's, quick, kill-only, ending and unknown sessions can't be attached", () => {
        const ready = run(...READY);
        for (const id of [MINE.id, QUICK.id, STUCK.id, OLD.id, "ffffffff"]) {
            expect(reduceSessionManager(ready, { type: "attach", id })).toBe(ready);
        }
        const ending = run(...READY, { type: "end", id: DETACHED.id }, { type: "end", id: DETACHED.id });
        expect(reduceSessionManager(ending, { type: "attach", id: DETACHED.id })).toBe(ending);
    });

    test("attachBlock says why", () => {
        expect(attachBlock(MINE, MINE.id)).toBe("this-tab");
        expect(attachBlock(QUICK, MINE.id)).toBe("quick");
        expect(attachBlock(STUCK, MINE.id)).toBe("kill-only");
        expect(attachBlock(OLD, MINE.id)).toBe("kill-only");
        expect(attachBlock(DETACHED, MINE.id)).toBeNull();
        expect(attachBlock(ELSEWHERE, null)).toBeNull();
    });
});

describe("end", () => {
    test("asks first, then marks the session as ending", () => {
        const asked = run(...READY, { type: "end", id: STUCK.id });
        expect(asked.confirm).toEqual({ id: STUCK.id, kind: "end" });
        expect(asked.ending).toEqual([]);
        const sent = reduceSessionManager(asked, { type: "end", id: STUCK.id });
        expect(sent.confirm).toBeNull();
        expect(sent.ending).toEqual([STUCK.id]);
    });

    test("every kind of session can be ended, this tab's included", () => {
        for (const s of ALL) {
            const ended = run(...READY, { type: "end", id: s.id }, { type: "end", id: s.id });
            expect(ended.ending).toEqual([s.id]);
        }
    });

    test("a second End while one is in flight doesn't apply", () => {
        const sent = run(...READY, { type: "end", id: DETACHED.id }, { type: "end", id: DETACHED.id });
        expect(reduceSessionManager(sent, { type: "end", id: DETACHED.id })).toBe(sent);
    });

    test("the row stays ending until the broadcast drops it", () => {
        const sent = run(...READY, { type: "end", id: DETACHED.id }, { type: "end", id: DETACHED.id });
        const still = reduceSessionManager(sent, { type: "updated", sessions: ALL });
        expect(still.ending).toEqual([DETACHED.id]);
        const gone = reduceSessionManager(sent, {
            type: "updated",
            sessions: ALL.filter((s) => s !== DETACHED),
        });
        expect(gone.ending).toEqual([]);
    });

    test("endFailed puts the row back and shows the reason", () => {
        const sent = run(...READY, { type: "end", id: DETACHED.id }, { type: "end", id: DETACHED.id });
        const failed = reduceSessionManager(sent, { type: "endFailed", id: DETACHED.id, message: "nope" });
        expect(failed.ending).toEqual([]);
        expect(failed.error).toBe("nope");
        expect(reduceSessionManager(failed, { type: "endFailed", id: DETACHED.id, message: "x" })).toBe(failed);
    });

    test("cancelConfirm drops the question", () => {
        const asked = run(...READY, { type: "end", id: DETACHED.id });
        const cancelled = reduceSessionManager(asked, { type: "cancelConfirm" });
        expect(cancelled.confirm).toBeNull();
        expect(reduceSessionManager(cancelled, { type: "cancelConfirm" })).toBe(cancelled);
    });

    test("a confirm for a session that leaves the list is dropped", () => {
        const asked = run(...READY, { type: "end", id: DETACHED.id });
        const s = reduceSessionManager(asked, { type: "updated", sessions: [MINE] });
        expect(s.confirm).toBeNull();
    });
});

describe("closed and current", () => {
    test("closed closes and clears the attach", () => {
        const attached = run(...READY, { type: "attach", id: DETACHED.id });
        const closed = reduceSessionManager(attached, { type: "closed" });
        expect(closed.attach).toBeNull();
        expect(reduceSessionManager(closed, { type: "closed" })).toBe(closed);
    });

    test("currentChanged applies only on a change", () => {
        const ready = run(...READY);
        expect(reduceSessionManager(ready, { type: "currentChanged", current: MINE.id })).toBe(ready);
        expect(reduceSessionManager(ready, { type: "currentChanged", current: DETACHED.id }).current).toBe(DETACHED.id);
    });
});

describe("labels", () => {
    test("sessionLabel is the nickname, else the id", () => {
        expect(sessionLabel(ELSEWHERE)).toBe("builder");
        expect(sessionLabel(DETACHED)).toBe(DETACHED.id);
    });

    test("stateLabel", () => {
        expect(stateLabel(MINE, MINE.id)).toBe("attached here");
        expect(stateLabel(ELSEWHERE, MINE.id)).toBe("attached");
        expect(stateLabel(DETACHED, MINE.id)).toBe("detached");
        expect(stateLabel(STUCK, MINE.id)).toBe("not responding");
        expect(stateLabel(OLD, MINE.id)).toBe("older version");
    });

    test("sessionDetails", () => {
        expect(sessionDetails(DETACHED, "9:15 AM")).toBe("persistent · 80×24 · started 9:15 AM");
        expect(sessionDetails(QUICK, "")).toBe("quick · 80×24");
    });

    test("formatCreated: time alone today, date and time otherwise, the year only when not this year", () => {
        const now = new Date(2026, 10, 28, 18, 0);
        const today = new Date(2026, 10, 28, 9, 5).toISOString();
        const earlier = new Date(2026, 10, 20, 9, 5).toISOString();
        const lastYear = new Date(2025, 10, 20, 9, 5).toISOString();
        // ICU versions differ in the space before AM (some use U+202F).
        const fmt = (iso: string) => formatCreated(iso, now, "en-US").replace(/\s/g, " ");
        expect(fmt(today)).toBe("9:05 AM");
        expect(fmt(earlier)).toBe("Nov 20, 9:05 AM");
        expect(fmt(lastYear)).toBe("Nov 20, 2025, 9:05 AM");
        expect(formatCreated("not a date", now)).toBe("");
    });

    test("confirmMessage", () => {
        expect(confirmMessage({ id: ELSEWHERE.id, kind: "take-over" }, ELSEWHERE, MINE.id)).toContain("takes it over");
        expect(confirmMessage({ id: MINE.id, kind: "end" }, MINE, MINE.id)).toStartWith("This tab's session");
        expect(confirmMessage({ id: DETACHED.id, kind: "end" }, DETACHED, MINE.id)).toStartWith("The session");
    });
});
