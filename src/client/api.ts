import {
    isCreatedSession,
    isSessionInfo,
    isSessionList,
    isThemeActivateResponse,
    isEditProfileResponse,
    isExportThemeResponse,
    isImportThemeResponse,
    isSettingsConfig,
    isThemeLists,
} from "./types.ts";
import type {
    CreatedSession,
    CreateSessionRequest,
    ImportThemeResponse,
    SessionInfo,
    ThemeActivateResponse,
    ThemeLists,
    Palette,
    ProfileConfig,
    EditProfileResponse,
    ExportThemeResponse,
    SettingsConfig,
    ThemeMetadata,
} from "./types.ts";

/** The run token set by setApiToken, or null to use the page's own. */
let runToken: string | null = null;

/**
 * Sets the token apiFetch sends, overriding the page's own. A tab opened with a
 * persistent session's own token gets the run token in the session's "attached"
 * control message (the token exchange) and passes it here; null goes back to the
 * page's token.
 */
export function setApiToken(token: string | null): void {
    runToken = token;
}

/**
 * apiToken returns the token API calls carry: the one setApiToken set, else the
 * page's own (`search`, its query string), else null.
 */
export function apiToken(search: string): string | null {
    return runToken ?? new URLSearchParams(search).get("token");
}

/**
 * fetch() for the server's JSON API, which requires the run token as an
 * "Authorization: Bearer" header on every endpoint. The token is apiToken's: from
 * setApiToken, or the page's own query string; it is absent in no-auth mode, and
 * under bun test, which has no window, in which case the request goes out unchanged.
 */
export function apiFetch(input: string, init?: RequestInit): Promise<Response> {
    const search = typeof window !== "undefined" ? (window.location?.search ?? "") : "";
    const token = apiToken(search);
    if (!token) return init ? fetch(input, init) : fetch(input);
    const headers = new Headers(init?.headers);
    headers.set("Authorization", `Bearer ${token}`);
    return fetch(input, { ...init, headers });
}

/**
 * POSTs to /add-theme to apply and persist the chosen theme.
 * Returns the activated theme config so the caller can apply it to the terminal.
 * Throws if the request fails or the response fails the type guard.
 */
export async function postAddTheme(name: string): Promise<ThemeActivateResponse> {
    const res = await apiFetch("/add-theme", {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({ theme: name }),
    });
    if (!res.ok) throw new Error(`Failed to select theme "${name}": ${res.status}`);
    const parsed: unknown = await res.json();
    if (!isThemeActivateResponse(parsed)) throw new Error(`Unexpected add-theme response shape`);
    return parsed;
}

/**
 * POSTs to /theme-config to activate the named theme.
 * Throws if the request fails or the response fails the type guard.
 */
export async function postThemeConfig(name: string): Promise<ThemeActivateResponse> {
    const res = await apiFetch(`/theme-config?name=${encodeURIComponent(name)}`, { method: "POST" });
    if (!res.ok) throw new Error(`Failed to activate theme "${name}": ${res.status}`);
    const parsed: unknown = await res.json();
    if (!isThemeActivateResponse(parsed)) throw new Error(`Unexpected theme-config response shape`);
    return parsed;
}

/**
 * GETs /theme?name=<name> to retrieve palette preview data.
 * Throws if the request fails or the response shape is invalid.
 */
export async function getThemePalette(name: string): Promise<Palette> {
    const res = await apiFetch(`/theme?name=${encodeURIComponent(name)}`);
    if (!res.ok) throw new Error(`Failed to fetch palette for theme "${name}": ${res.status}`);
    const parsed: unknown = await res.json();
    if (
        typeof parsed !== "object" ||
        parsed === null ||
        !Array.isArray((parsed as Record<string, unknown>)["normal"]) ||
        !Array.isArray((parsed as Record<string, unknown>)["bright"])
    ) {
        throw new Error(`Unexpected palette response shape for theme "${name}"`);
    }
    return parsed as Palette;
}

/**
 * POSTs to /save-config with the selected theme name.
 * Does not check the response status (fire-and-forget, caller handles reload).
 */
export async function postSaveConfig(theme: string): Promise<void> {
    await apiFetch("/save-config", {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({ theme }),
    });
}

/**
 * GETs /theme-config?name=<name> to retrieve all color fields for a theme.
 * Throws if the request fails or the response fails the type guard.
 */
export async function getThemeConfig(name: string): Promise<ThemeActivateResponse> {
    const res = await apiFetch(`/theme-config?name=${encodeURIComponent(name)}`);
    if (!res.ok) throw new Error(`Failed to fetch config for theme "${name}": ${res.status}`);
    const parsed: unknown = await res.json();
    if (!isThemeActivateResponse(parsed)) throw new Error(`Unexpected theme-config response shape`);
    return parsed;
}

/**
 * GETs /profile-config?name=<name> to retrieve all fields for a stored profile.
 * Throws if the request fails or the response shape is invalid.
 */
export async function getProfileConfig(name: string): Promise<ProfileConfig> {
    const res = await apiFetch(`/profile-config?name=${encodeURIComponent(name)}`);
    if (!res.ok) throw new Error(`Failed to fetch config for profile "${name}": ${res.status}`);
    const parsed: unknown = await res.json();
    if (
        typeof parsed !== "object" ||
        parsed === null ||
        !Array.isArray((parsed as Record<string, unknown>)["commands"])
    ) {
        throw new Error(`Unexpected profile-config response shape for profile "${name}"`);
    }
    return parsed as ProfileConfig;
}

/**
 * POSTs to /edit-profile to create or overwrite a named profile.
 * Returns the updated list of non-default profile names.
 * Throws if the request fails or the response fails the type guard.
 */
export async function postEditProfile(name: string, profile: ProfileConfig): Promise<EditProfileResponse> {
    const res = await apiFetch("/edit-profile", {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({ name, profile }),
    });
    if (!res.ok) throw new Error(`Failed to edit profile "${name}": ${res.status}`);
    const parsed: unknown = await res.json();
    if (!isEditProfileResponse(parsed)) throw new Error(`Unexpected edit-profile response shape`);
    return parsed;
}

/**
 * POSTs to /delete-profile to remove a named profile.
 * Returns the updated list of non-default profile names.
 * Throws if the request fails or the response fails the type guard.
 */
export async function postDeleteProfile(name: string): Promise<EditProfileResponse> {
    const res = await apiFetch("/delete-profile", {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({ name }),
    });
    if (!res.ok) throw new Error(`Failed to delete profile "${name}": ${res.status}`);
    const parsed: unknown = await res.json();
    if (!isEditProfileResponse(parsed)) throw new Error(`Unexpected delete-profile response shape`);
    return parsed;
}

/**
 * GETs /settings to retrieve the current server and terminal settings.
 * Throws if the request fails or the response fails the type guard.
 */
export async function getSettings(): Promise<SettingsConfig> {
    const res = await apiFetch("/settings");
    if (!res.ok) throw new Error(`Failed to fetch settings: ${res.status}`);
    const parsed: unknown = await res.json();
    if (!isSettingsConfig(parsed)) throw new Error("Unexpected settings response shape");
    return parsed;
}

/**
 * POSTs to /settings to persist server and terminal settings.
 * Terminal fields apply to the live session; server fields require a restart.
 * Throws if the request fails or the response fails the type guard.
 */
export async function postSettings(settings: SettingsConfig): Promise<SettingsConfig> {
    const res = await apiFetch("/settings", {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify(settings),
    });
    if (!res.ok) throw new Error(`Failed to save settings: ${res.status}`);
    const parsed: unknown = await res.json();
    if (!isSettingsConfig(parsed)) throw new Error("Unexpected settings response shape");
    return parsed;
}

/**
 * POSTs to /edit-theme to create or overwrite a theme with the given name and colors.
 * Returns the activated theme config so the caller can apply it to the terminal.
 * Throws if the request fails or the response fails the type guard.
 */
export async function postEditTheme(
    name: string,
    theme: Record<string, string | number>
): Promise<ThemeActivateResponse> {
    const res = await apiFetch("/edit-theme", {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({ name, theme }),
    });
    if (!res.ok) {
        // A 400 carries the validation failure (e.g. a bad background image path)
        // as plain text, which the theme editor shows to the user as-is.
        const reason = (await res.text().catch(() => "")).trim();
        throw new Error(reason || `Failed to edit theme "${name}": ${res.status}`);
    }
    const parsed: unknown = await res.json();
    if (!isThemeActivateResponse(parsed)) throw new Error(`Unexpected edit-theme response shape`);
    return parsed;
}

/**
 * GETs /theme-package?name=<name>: the metadata recorded by the user-defined
 * theme's last export, used to fill in the export dialog. Resolves to {} for a
 * theme that has never been exported; throws if the request fails.
 */
export async function getThemePackage(name: string): Promise<Partial<ThemeMetadata>> {
    const res = await apiFetch(`/theme-package?name=${encodeURIComponent(name)}`);
    if (!res.ok) throw new Error(`Failed to fetch package details for theme "${name}": ${res.status}`);
    const parsed: unknown = await res.json();
    if (typeof parsed !== "object" || parsed === null) throw new Error(`Unexpected theme-package response shape`);
    const details: Partial<ThemeMetadata> = {};
    for (const key of ["repo", "author", "description", "themeVersion"] as const) {
        const value = (parsed as Record<string, unknown>)[key];
        if (typeof value === "string") details[key] = value;
    }
    return details;
}

/**
 * POSTs to /export-theme to write the saved user-defined theme `name` as a
 * .b3theme package at `path` on the server's filesystem, recording `metadata`
 * in the package's manifest; the server also saves it with the theme for the
 * next export. Resolves to the path actually written (".b3theme" is appended
 * when missing); on failure throws the server's plain-text reason (e.g. the
 * file already exists) when there is one.
 */
export async function postExportTheme(
    name: string,
    path: string,
    metadata: ThemeMetadata
): Promise<ExportThemeResponse> {
    const res = await apiFetch("/export-theme", {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({ ...metadata, name, path }),
    });
    if (!res.ok) {
        const reason = (await res.text().catch(() => "")).trim();
        throw new Error(reason || `Failed to export theme "${name}": ${res.status}`);
    }
    const parsed: unknown = await res.json();
    if (!isExportThemeResponse(parsed)) throw new Error(`Unexpected export-theme response shape`);
    return parsed;
}

/**
 * Thrown by postImportTheme when the package is a new version of an installed theme
 * and replacing it wasn't approved (409). The message is the server's description of
 * the upgrade, which says when the author or repository changed; call postImportTheme
 * again with replace = true to go ahead.
 */
export class ThemeUpgradeRequiredError extends Error {
    constructor(message: string) {
        super(message);
        this.name = "ThemeUpgradeRequiredError";
    }
}

/** Throws the response's plain-text reason when there is one, else fallback. */
async function throwResponseReason(res: Response, fallback: string): Promise<never> {
    const reason = (await res.text().catch(() => "")).trim();
    throw new Error(reason || `${fallback}: ${res.status}`);
}

/**
 * POSTs to /import-theme to install the .b3theme package at `path` on the server's
 * filesystem. The theme is installed, not activated. A new version of an installed
 * theme throws ThemeUpgradeRequiredError unless `replace` is true; any other failure
 * throws the server's reason.
 */
export async function postImportTheme(path: string, replace = false): Promise<ImportThemeResponse> {
    const res = await apiFetch("/import-theme", {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({ path, replace }),
    });
    if (res.status === 409) {
        throw new ThemeUpgradeRequiredError(
            (await res.text().catch(() => "")).trim() || "This theme is already installed."
        );
    }
    if (!res.ok) await throwResponseReason(res, "Failed to import theme");
    const parsed: unknown = await res.json();
    if (!isImportThemeResponse(parsed)) throw new Error(`Unexpected import-theme response shape`);
    return parsed;
}

/**
 * POSTs to /copy-theme to save a copy of the theme `name`, of any source, as the new
 * user theme `newName`. The copy is added to the Themes menu but not activated.
 * Throws the server's reason on failure (e.g. the name is taken).
 */
export async function postCopyTheme(name: string, newName: string): Promise<ThemeActivateResponse> {
    const res = await apiFetch("/copy-theme", {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({ name, newName }),
    });
    if (!res.ok) await throwResponseReason(res, `Failed to copy theme "${name}"`);
    const parsed: unknown = await res.json();
    if (!isThemeActivateResponse(parsed)) throw new Error(`Unexpected copy-theme response shape`);
    return parsed;
}

/**
 * POSTs to /delete-theme to permanently delete the theme `name`: a user theme is
 * deleted, an installed one uninstalled, and a built-in one removed from the Themes
 * menu. Resolves to the updated theme lists; throws the server's reason on failure.
 */
export async function postDeleteTheme(name: string): Promise<ThemeLists> {
    const res = await apiFetch("/delete-theme", {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({ name }),
    });
    if (!res.ok) await throwResponseReason(res, `Failed to delete theme "${name}"`);
    const parsed: unknown = await res.json();
    if (!isThemeLists(parsed)) throw new Error(`Unexpected delete-theme response shape`);
    return { themeNames: parsed.themeNames, themes: parsed.themes };
}

/** The /sessions/<name> path for a session id or nickname. */
export function sessionPath(name: string): string {
    return `/sessions/${encodeURIComponent(name)}`;
}

/** GETs /sessions: every live session, oldest first. */
export async function getSessions(): Promise<SessionInfo[]> {
    const res = await apiFetch("/sessions");
    if (!res.ok) await throwResponseReason(res, "Failed to list sessions");
    const parsed: unknown = await res.json();
    if (!isSessionList(parsed)) throw new Error("Unexpected sessions response shape");
    return parsed;
}

/**
 * POSTs to /sessions to start a persistent session. Resolves to the session and its
 * own token, which its URL carries; throws the server's reason on failure (e.g. the
 * nickname is taken).
 */
export async function postCreateSession(req: CreateSessionRequest = {}): Promise<CreatedSession> {
    const res = await apiFetch("/sessions", {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify(req),
    });
    if (!res.ok) await throwResponseReason(res, "Failed to create session");
    const parsed: unknown = await res.json();
    if (!isCreatedSession(parsed)) throw new Error("Unexpected create-session response shape");
    return parsed;
}

/**
 * PATCHes /sessions/<name> to set the session's nickname ("" clears it). name is an
 * id or a nickname. Throws the server's reason on failure (e.g. another running
 * session has that nickname).
 */
export async function patchSessionNickname(name: string, nickname: string): Promise<SessionInfo> {
    const res = await apiFetch(sessionPath(name), {
        method: "PATCH",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({ nickname }),
    });
    if (!res.ok) await throwResponseReason(res, `Failed to rename session "${name}"`);
    const parsed: unknown = await res.json();
    if (!isSessionInfo(parsed)) throw new Error("Unexpected rename-session response shape");
    return parsed;
}

/**
 * DELETEs /sessions/<name> to kill the session. name is an id or a nickname. The
 * session leaves the list once it has ended, which the sessions broadcast reports.
 */
export async function deleteSession(name: string): Promise<void> {
    const res = await apiFetch(sessionPath(name), { method: "DELETE" });
    if (!res.ok) await throwResponseReason(res, `Failed to end session "${name}"`);
}
