import { describe, expect, it } from "bun:test";
import { isCreatedSession, isSessionControl, isSessionInfo, isSessionList, isSessionsBroadcast } from "./types.ts";

const info = {
    id: "3f9a0c12",
    nickname: "builder",
    mode: "persistent",
    profile: "default",
    state: "detached",
    attached: false,
    createdAt: "2026-11-29T10:00:00Z",
    cols: 80,
    rows: 24,
};

describe("isSessionInfo", () => {
    it("accepts the server's shape", () => {
        expect(isSessionInfo(info)).toBe(true);
    });

    it("accepts every state", () => {
        for (const state of ["attached", "detached", "not-responding", "needs-old-version"]) {
            expect(isSessionInfo({ ...info, state })).toBe(true);
        }
    });

    it("rejects an unknown mode or state", () => {
        expect(isSessionInfo({ ...info, mode: "forever" })).toBe(false);
        expect(isSessionInfo({ ...info, state: "asleep" })).toBe(false);
    });

    it("rejects missing or mistyped fields", () => {
        const { nickname: _, ...noNickname } = info;
        expect(isSessionInfo(noNickname)).toBe(false);
        expect(isSessionInfo({ ...info, cols: "80" })).toBe(false);
        expect(isSessionInfo(null)).toBe(false);
    });
});

describe("isSessionList", () => {
    it("accepts an empty list and a list of sessions", () => {
        expect(isSessionList([])).toBe(true);
        expect(isSessionList([info, { ...info, id: "00000001" }])).toBe(true);
    });

    it("rejects a list with a bad entry", () => {
        expect(isSessionList([info, {}])).toBe(false);
        expect(isSessionList({})).toBe(false);
    });
});

describe("isCreatedSession", () => {
    it("requires the session's token", () => {
        expect(isCreatedSession({ ...info, token: "tok" })).toBe(true);
        expect(isCreatedSession(info)).toBe(false);
    });
});

describe("isSessionsBroadcast", () => {
    it("accepts the broadcast", () => {
        expect(isSessionsBroadcast({ type: "sessions", sessions: [info] })).toBe(true);
    });

    it("rejects another type or a bad list", () => {
        expect(isSessionsBroadcast({ type: "themes", sessions: [info] })).toBe(false);
        expect(isSessionsBroadcast({ type: "sessions", sessions: [{}] })).toBe(false);
    });
});

describe("isSessionControl", () => {
    it("accepts attached, with or without the session and run token", () => {
        expect(isSessionControl({ type: "session", state: "attached" })).toBe(true);
        expect(isSessionControl({ type: "session", state: "attached", session: info, runToken: "run" })).toBe(true);
        expect(isSessionControl({ type: "session", state: "attached", altScreen: true })).toBe(true);
        expect(isSessionControl({ type: "session", state: "attached", altScreen: "yes" })).toBe(false);
    });

    it("rejects attached with a bad session or token", () => {
        expect(isSessionControl({ type: "session", state: "attached", session: {} })).toBe(false);
        expect(isSessionControl({ type: "session", state: "attached", runToken: 5 })).toBe(false);
    });

    it("accepts taken-over and disconnected", () => {
        expect(isSessionControl({ type: "session", state: "taken-over" })).toBe(true);
        expect(isSessionControl({ type: "session", state: "disconnected" })).toBe(true);
    });

    it("accepts unavailable", () => {
        expect(isSessionControl({ type: "session", state: "unavailable" })).toBe(true);
    });

    it("requires exited's code", () => {
        expect(isSessionControl({ type: "session", state: "exited", code: 0 })).toBe(true);
        expect(isSessionControl({ type: "session", state: "exited", code: -1 })).toBe(true);
        expect(isSessionControl({ type: "session", state: "exited" })).toBe(false);
    });

    it("rejects other messages", () => {
        expect(isSessionControl({ type: "sessions", state: "attached" })).toBe(false);
        expect(isSessionControl({ type: "session", state: "napping" })).toBe(false);
        expect(isSessionControl("session")).toBe(false);
    });
});
