import { deleteSession, getSessions } from "../api.ts";
import {
    BASE_STYLES,
    BUTTON_STYLES,
    DESIGN_TOKENS,
    OVERLAY_STYLES,
    SAVE_ERROR_STYLES,
    TEXT_STYLES,
} from "../design.ts";
import type { SessionInfo } from "../types.ts";
import { closeOverlay } from "./overlay.ts";
import {
    attachBlock,
    confirmMessage,
    formatCreated,
    initialSessionManagerState,
    isKillOnly,
    reduceSessionManager,
    sessionDetails,
    sessionLabel,
    stateLabel,
    type SessionManagerAction,
    type SessionManagerState,
} from "./session-manager-state.ts";

/**
 * Interface for the b3tty-session-manager web component: the live sessions, with
 * Attach (in a new tab) and End.
 *
 * Attach doesn't open the tab itself: it dispatches b3tty-attach-session
 * ({ id }, bubbles + composed) synchronously in the click, so the listener can
 * window.open() while the browser still allows it, and then closes.
 */
export interface B3ttySessionManager {
    /** Opens the dialog and loads the list; current is the session this tab is attached to. */
    open(current: string | null): void;
    /** Applies a sessions broadcast; ignored while closed. */
    update(sessions: SessionInfo[]): void;
    /** The session this tab is attached to changed (e.g. a quick tab's first attach). */
    setCurrent(current: string | null): void;
    close(): void;
}

/** b3tty-attach-session's detail. */
export interface AttachSessionDetail {
    id: string;
}

/**
 * Returns true when el is a b3tty-session-manager element.
 */
export function isB3ttySessionManager(el: Element): el is HTMLElement & B3ttySessionManager {
    return el.tagName.toLowerCase() === "b3tty-session-manager";
}

interface RowParts {
    row: HTMLLIElement;
    name: HTMLSpanElement;
    here: HTMLSpanElement;
    id: HTMLSpanElement;
    details: HTMLSpanElement;
    state: HTMLSpanElement;
    attachBtn: HTMLButtonElement;
    endBtn: HTMLButtonElement;
    confirm: HTMLDivElement;
    confirmMsg: HTMLSpanElement;
    confirmCancel: HTMLButtonElement;
    confirmOk: HTMLButtonElement;
}

const ROW_TEMPLATE = `
    <div class="row-main">
        <div class="title-line">
            <span class="name"></span>
            <span class="badge accent here">this tab</span>
        </div>
        <div class="meta"><span class="id"></span><span class="details"></span></div>
    </div>
    <span class="state"></span>
    <div class="row-actions">
        <button class="inline-btn attach-btn">Attach</button>
        <button class="inline-btn end-btn">End</button>
    </div>
    <div class="confirm" role="alert">
        <span class="confirm-msg"></span>
        <div class="confirm-actions">
            <button class="inline-btn confirm-cancel">Cancel</button>
            <button class="inline-btn confirm-ok"></button>
        </div>
    </div>
`;

if (typeof HTMLElement !== "undefined") {
    class B3ttySessionManagerImpl extends HTMLElement implements B3ttySessionManager {
        #shadow: ShadowRoot;
        #state: SessionManagerState = initialSessionManagerState;
        #rows = new Map<string, RowParts>();
        #list: HTMLUListElement;
        #status: HTMLParagraphElement;
        #error: HTMLSpanElement;
        #closeBtn: HTMLButtonElement;

        constructor() {
            super();
            this.#shadow = this.attachShadow({ mode: "open" });
            this.#shadow.innerHTML = `
                <style>
                    ${DESIGN_TOKENS}
                    ${BASE_STYLES}
                    ${OVERLAY_STYLES}
                    ${TEXT_STYLES}
                    ${BUTTON_STYLES}
                    ${SAVE_ERROR_STYLES}
                    .modal {
                        width: min(640px, 100%); max-height: 100%; padding: var(--space-2xl);
                        display: flex; flex-direction: column; gap: var(--space-lg);
                    }
                    .intro { margin: calc(-1 * var(--space-sm)) 0 0; }
                    .status { margin: 0; font-size: var(--font-size-md); color: var(--color-text-subtle); }
                    .status[hidden], [hidden] { display: none !important; }
                    .list {
                        list-style: none; margin: 0; padding: 0;
                        display: flex; flex-direction: column; gap: var(--space-xs);
                        overflow-y: auto; min-height: 0;
                    }
                    .row {
                        display: grid; grid-template-columns: 1fr auto auto; align-items: center;
                        column-gap: var(--space-lg); row-gap: var(--space-sm);
                        padding: var(--space-sm) var(--space-md);
                        background: var(--color-surface-card);
                        border: 2px solid transparent; border-radius: var(--radius-sm);
                    }
                    .row.current { border-color: var(--color-accent); background: var(--color-surface-selected); }
                    .row.ending { opacity: var(--opacity-disabled); }
                    .row-main { min-width: 0; display: flex; flex-direction: column; gap: var(--space-3xs); }
                    .title-line { display: flex; align-items: center; gap: var(--space-xs); min-width: 0; }
                    .name {
                        font-size: var(--font-size-md); font-weight: var(--font-weight-semibold);
                        overflow: hidden; text-overflow: ellipsis; white-space: nowrap;
                    }
                    .meta { font-size: var(--font-size-xs); color: var(--color-muted); }
                    .id { font-family: var(--font-family-mono); margin-right: var(--space-sm); }
                    .state { font-size: var(--font-size-sm); color: var(--color-text-subtle); white-space: nowrap; }
                    .state.kill-only { color: var(--color-warning); }
                    .row-actions { display: flex; gap: var(--space-xs); justify-content: flex-end; }
                    .confirm {
                        grid-column: 1 / -1;
                        display: flex; align-items: center; gap: var(--space-md); flex-wrap: wrap;
                        padding: var(--space-xs) var(--space-sm);
                        border: 1px solid var(--color-warning-border); border-radius: var(--radius-sm);
                        background: var(--color-warning-bg); color: var(--color-warning);
                        font-size: var(--font-size-sm); line-height: var(--line-height-body);
                    }
                    .confirm-msg { flex: 1; min-width: 200px; }
                    .confirm-actions { display: flex; gap: var(--space-xs); }
                    .confirm-ok.take-over {
                        border-color: var(--color-accent); background: var(--color-accent); color: var(--color-on-accent);
                    }
                    .confirm-ok.take-over:not(:disabled):hover { background: var(--color-accent-hover); }
                    .confirm-ok.end {
                        border-color: var(--color-destructive-solid); background: var(--color-destructive-solid);
                        color: var(--color-on-destructive);
                    }
                    .confirm-ok.end:not(:disabled):hover { background: var(--color-destructive-solid-hover); }
                    .actions { margin-top: var(--space-xs); }
                </style>
                <div class="overlay">
                    <div class="modal" role="dialog" aria-modal="true" aria-labelledby="title">
                        <h2 class="modal-title" id="title">Sessions</h2>
                        <p class="intro field-desc">
                            Attach opens a session in a new tab. Quick sessions belong to the tab
                            that opened them and can only be ended.
                        </p>
                        <p class="status" role="status"></p>
                        <ul class="list"></ul>
                        <div class="actions">
                            <span class="save-error" role="alert"></span>
                            <button class="ok-btn close-btn">Close</button>
                        </div>
                    </div>
                </div>
            `;
            this.#list = this.#shadow.querySelector(".list")!;
            this.#status = this.#shadow.querySelector(".status")!;
            this.#error = this.#shadow.querySelector(".save-error")!;
            this.#closeBtn = this.#shadow.querySelector(".close-btn")!;
            this.#closeBtn.addEventListener("click", () => this.close());
        }

        open(current: string | null): void {
            this.#dispatch({ type: "opened", current });
            this.setAttribute("open", "");
            this.#closeBtn.focus();
            void this.#load(this.#state.openId);
        }

        update(sessions: SessionInfo[]): void {
            this.#dispatch({ type: "updated", sessions });
        }

        setCurrent(current: string | null): void {
            this.#dispatch({ type: "currentChanged", current });
        }

        close(): void {
            this.#dispatch({ type: "closed" });
            closeOverlay(this);
        }

        #dispatch(action: SessionManagerAction): void {
            this.#state = reduceSessionManager(this.#state, action);
            this.#render();
        }

        async #load(openId: number): Promise<void> {
            try {
                const sessions = await getSessions();
                this.#dispatch({ type: "loaded", openId, sessions });
            } catch (err) {
                const message = err instanceof TypeError ? "the b3tty server isn't reachable" : errorText(err);
                this.#dispatch({ type: "loadFailed", openId, message: `Couldn't list sessions: ${message}` });
            }
        }

        #attach(id: string): void {
            this.#dispatch({ type: "attach", id });
            const target = this.#state.attach;
            if (target === null) {
                // Asked to confirm a take-over: the confirm's own Cancel is the safe default.
                if (this.#state.confirm?.id === id) this.#rows.get(id)?.confirmCancel.focus();
                return;
            }
            this.dispatchEvent(
                new CustomEvent<AttachSessionDetail>("b3tty-attach-session", {
                    detail: { id: target },
                    bubbles: true,
                    composed: true,
                })
            );
            this.close();
        }

        async #end(id: string): Promise<void> {
            const before = this.#state;
            this.#dispatch({ type: "end", id });
            const state = this.#state;
            if (state === before) return;
            if (state.confirm?.id === id) {
                this.#rows.get(id)?.confirmCancel.focus();
                return;
            }
            if (!state.ending.includes(id) || before.ending.includes(id)) return;
            this.#closeBtn.focus();
            try {
                await deleteSession(id);
            } catch (err) {
                this.#dispatch({ type: "endFailed", id, message: errorText(err) });
            }
        }

        #cancelConfirm(): void {
            const confirm = this.#state.confirm;
            this.#dispatch({ type: "cancelConfirm" });
            if (!confirm) return;
            const row = this.#rows.get(confirm.id);
            (confirm.kind === "end" ? row?.endBtn : row?.attachBtn)?.focus();
        }

        #makeRow(id: string): RowParts {
            const row = document.createElement("li");
            row.className = "row";
            row.innerHTML = ROW_TEMPLATE;
            const q = <T extends Element>(sel: string): T => row.querySelector<T>(sel)!;
            const parts: RowParts = {
                row,
                name: q<HTMLSpanElement>(".name"),
                here: q<HTMLSpanElement>(".here"),
                id: q<HTMLSpanElement>(".id"),
                details: q<HTMLSpanElement>(".details"),
                state: q<HTMLSpanElement>(".state"),
                attachBtn: q<HTMLButtonElement>(".attach-btn"),
                endBtn: q<HTMLButtonElement>(".end-btn"),
                confirm: q<HTMLDivElement>(".confirm"),
                confirmMsg: q<HTMLSpanElement>(".confirm-msg"),
                confirmCancel: q<HTMLButtonElement>(".confirm-cancel"),
                confirmOk: q<HTMLButtonElement>(".confirm-ok"),
            };
            parts.attachBtn.addEventListener("click", () => this.#attach(id));
            parts.endBtn.addEventListener("click", () => void this.#end(id));
            parts.confirmCancel.addEventListener("click", () => this.#cancelConfirm());
            parts.confirmOk.addEventListener("click", () => {
                if (this.#state.confirm?.kind === "take-over") this.#attach(id);
                else void this.#end(id);
            });
            return parts;
        }

        /** Brings the DOM in line with #state. Safe to call at any time. */
        #render(): void {
            const state = this.#state;

            const status =
                state.phase === "loading"
                    ? "Loading sessions…"
                    : state.phase === "error"
                      ? (state.error ?? "")
                      : state.phase === "ready" && state.sessions.length === 0
                        ? "No sessions are running."
                        : "";
            this.#status.textContent = status;
            this.#status.hidden = status === "";

            const endError = state.phase === "ready" ? state.error : null;
            this.#error.textContent = endError ?? "";
            this.#error.classList.toggle("visible", endError !== null);

            // Rows are kept by id and updated in place, so focus and the confirm
            // survive a broadcast; they're only moved when the order changes.
            const sessions = state.phase === "ready" ? state.sessions : [];
            const ids = new Set(sessions.map((s) => s.id));
            for (const [id, parts] of this.#rows) {
                if (!ids.has(id)) {
                    parts.row.remove();
                    this.#rows.delete(id);
                }
            }
            sessions.forEach((s, i) => {
                let parts = this.#rows.get(s.id);
                if (!parts) {
                    parts = this.#makeRow(s.id);
                    this.#rows.set(s.id, parts);
                }
                if (this.#list.children[i] !== parts.row) {
                    this.#list.insertBefore(parts.row, this.#list.children[i] ?? null);
                }
                this.#renderRow(parts, s, state);
            });
        }

        #renderRow(parts: RowParts, s: SessionInfo, state: SessionManagerState): void {
            const isCurrent = s.id === state.current;
            const ending = state.ending.includes(s.id);
            const confirm = state.confirm?.id === s.id ? state.confirm : null;

            parts.row.classList.toggle("current", isCurrent);
            parts.row.classList.toggle("ending", ending);
            parts.name.textContent = sessionLabel(s);
            parts.name.title = sessionLabel(s);
            parts.here.hidden = !isCurrent;
            // The id is the title when there's no nickname, so it isn't repeated.
            parts.id.textContent = s.nickname ? s.id : "";
            parts.id.hidden = !s.nickname;
            parts.details.textContent = sessionDetails(s, formatCreated(s.createdAt));
            parts.state.textContent = ending ? "ending…" : stateLabel(s, state.current);
            parts.state.classList.toggle("kill-only", isKillOnly(s.state));

            parts.attachBtn.hidden = attachBlock(s, state.current) !== null;
            parts.attachBtn.title = s.attached ? "Attached in another tab: attaching takes it over" : "";
            parts.attachBtn.disabled = ending || confirm !== null;
            parts.endBtn.disabled = ending || confirm !== null;
            parts.endBtn.title = isKillOnly(s.state) ? "This session can only be ended" : "";

            parts.confirm.hidden = confirm === null;
            if (confirm) {
                parts.confirmMsg.textContent = confirmMessage(confirm, s, state.current);
                parts.confirmOk.textContent = confirm.kind === "take-over" ? "Take Over" : "End Session";
                parts.confirmOk.classList.toggle("take-over", confirm.kind === "take-over");
                parts.confirmOk.classList.toggle("end", confirm.kind === "end");
            }
        }
    }

    customElements.define("b3tty-session-manager", B3ttySessionManagerImpl);
}

function errorText(err: unknown): string {
    return err instanceof Error ? err.message : String(err);
}
