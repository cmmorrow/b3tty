import { BASE_STYLES, BUTTON_STYLES, DESIGN_TOKENS, OVERLAY_STYLES } from "../design.ts";

/**
 * show()'s options: an action button, shown before OK, that dispatches
 * b3tty-dialog-action; dismissable false hides OK, leaving the action as the only
 * way to close it.
 */
export interface DialogOptions {
    action?: string;
    dismissable?: boolean;
}

/**
 * Interface for the b3tty-dialog web component: a message with an OK button, and
 * optionally an action button (Re-attach, Retry) that hides the dialog and
 * dispatches b3tty-dialog-action (bubbles + composed). The concrete class is
 * defined conditionally so that importing this module in non-browser environments
 * (e.g. bun test) does not throw a ReferenceError for HTMLElement.
 */
export interface B3ttyDialog {
    show(message: string, options?: DialogOptions): void;
    hide(): void;
}

/**
 * Returns true when el exposes the B3ttyDialog contract (show/hide methods).
 * Use this instead of `as unknown as B3ttyDialog` to preserve type safety.
 */
export function isB3ttyDialog(el: Element): el is HTMLElement & B3ttyDialog {
    const r = el as unknown as Record<string, unknown>;
    return typeof r["show"] === "function" && typeof r["hide"] === "function";
}

if (typeof HTMLElement !== "undefined") {
    class B3ttyDialogImpl extends HTMLElement implements B3ttyDialog {
        constructor() {
            super();
            const shadow = this.attachShadow({ mode: "open" });
            shadow.innerHTML = `
                <style>
                    ${DESIGN_TOKENS}
                    ${BASE_STYLES}
                    ${OVERLAY_STYLES}
                    ${BUTTON_STYLES}
                    .modal {
                        padding: var(--space-3xl);
                        display: flex;
                        flex-direction: column;
                        align-items: center;
                        gap: var(--space-2xl);
                    }
                    p {
                        margin: 0;
                        font-size: var(--font-size-lg);
                        text-align: center;
                    }
                    .actions {
                        display: flex;
                        gap: var(--space-sm);
                    }
                </style>
                <div class="overlay">
                    <div class="modal" role="dialog" aria-modal="true">
                        <p></p>
                        <div class="actions">
                            <button class="cancel-btn action-btn" hidden></button>
                            <button class="ok-btn">OK</button>
                        </div>
                    </div>
                </div>
            `;
            shadow.querySelector(".ok-btn")!.addEventListener("click", () => this.hide());
            shadow.querySelector(".action-btn")!.addEventListener("click", () => {
                this.hide();
                this.dispatchEvent(new CustomEvent("b3tty-dialog-action", { bubbles: true, composed: true }));
            });
        }

        show(message: string, options: DialogOptions = {}): void {
            const shadow = this.shadowRoot!;
            shadow.querySelector("p")!.textContent = message;
            const action = shadow.querySelector<HTMLButtonElement>(".action-btn")!;
            action.textContent = options.action ?? "";
            action.hidden = !options.action;
            const ok = shadow.querySelector<HTMLButtonElement>(".ok-btn")!;
            // Without an action there must be OK, or the dialog could never close.
            ok.hidden = options.dismissable === false && !!options.action;
            this.setAttribute("open", "");
            (options.action ? action : ok).focus();
        }

        hide(): void {
            this.removeAttribute("open");
        }
    }

    customElements.define("b3tty-dialog", B3ttyDialogImpl);
}
