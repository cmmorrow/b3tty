import { BASE_STYLES, DESIGN_TOKENS } from "../design.ts";

/**
 * Interface for the b3tty-session-badge web component: a small status line in the
 * terminal's bottom-right corner, shown while a persistent tab reconnects. It never
 * takes focus or clicks, so typing stays with the terminal. The concrete class is
 * defined conditionally so that importing this module under bun test (no DOM)
 * doesn't throw.
 */
export interface B3ttySessionBadge {
    /** Shows text, or hides the badge for null. */
    setText(text: string | null): void;
}

/** Returns true when el exposes the B3ttySessionBadge contract. */
export function isB3ttySessionBadge(el: Element): el is HTMLElement & B3ttySessionBadge {
    return typeof (el as unknown as Record<string, unknown>)["setText"] === "function";
}

if (typeof HTMLElement !== "undefined") {
    class B3ttySessionBadgeImpl extends HTMLElement implements B3ttySessionBadge {
        constructor() {
            super();
            const shadow = this.attachShadow({ mode: "open" });
            shadow.innerHTML = `
                <style>
                    ${DESIGN_TOKENS}
                    ${BASE_STYLES}
                    :host {
                        position: fixed;
                        right: var(--space-lg);
                        bottom: var(--space-lg);
                        z-index: var(--z-dropdown);
                        pointer-events: none;
                        display: none;
                    }
                    :host([open]) { display: block; }
                    .badge {
                        display: flex;
                        align-items: center;
                        gap: var(--space-xs);
                        padding: var(--space-2xs) var(--space-md);
                        border-radius: var(--radius-full);
                        border: 1px solid var(--color-warning-border);
                        background: var(--color-warning-bg);
                        color: var(--color-warning);
                        font-size: var(--font-size-sm);
                        box-shadow: var(--shadow-dropdown);
                    }
                    .dot {
                        width: 6px;
                        height: 6px;
                        border-radius: var(--radius-full);
                        background: currentColor;
                        animation: pulse 1.2s ease-in-out infinite;
                    }
                    @keyframes pulse { 50% { opacity: 0.25; } }
                    @media (prefers-reduced-motion: reduce) { .dot { animation: none; } }
                </style>
                <div class="badge" role="status" aria-live="polite"><span class="dot"></span><span class="text"></span></div>
            `;
        }

        setText(text: string | null): void {
            this.shadowRoot!.querySelector(".text")!.textContent = text ?? "";
            this.toggleAttribute("open", text !== null);
        }
    }

    customElements.define("b3tty-session-badge", B3ttySessionBadgeImpl);
}
