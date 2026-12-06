import { afterEach, describe, expect, it } from "bun:test";
import { apiToken, sessionPath, setApiToken } from "./api.ts";

describe("apiToken", () => {
    afterEach(() => setApiToken(null));

    it("uses the page's token by default", () => {
        expect(apiToken("?token=run123")).toBe("run123");
    });

    it("is null with no token (no-auth mode)", () => {
        expect(apiToken("?profile=work")).toBeNull();
    });

    it("prefers the run token set by the token exchange over the page's session token", () => {
        setApiToken("run456");
        expect(apiToken("?session=3f9a0c12&token=sessiontok")).toBe("run456");
    });

    it("goes back to the page's token when reset", () => {
        setApiToken("run456");
        setApiToken(null);
        expect(apiToken("?token=run123")).toBe("run123");
    });
});

describe("sessionPath", () => {
    it("names a session by id", () => {
        expect(sessionPath("3f9a0c12")).toBe("/sessions/3f9a0c12");
    });

    it("URL-encodes a nickname", () => {
        expect(sessionPath("my build/1")).toBe("/sessions/my%20build%2F1");
    });
});
