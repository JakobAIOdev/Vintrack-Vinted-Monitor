"use client";

import { useEffect, useId, useRef, useState } from "react";
import { flushSync } from "react-dom";
import { Search, X } from "lucide-react";
import { Input } from "@/components/ui/input";
import { cn } from "@/lib/utils";

export function SearchField({
    value,
    onChange,
    label,
    clearLabel,
    closeLabel,
    placeholder,
    disabled,
    className,
}: {
    value: string;
    onChange: (value: string) => void;
    label: string;
    clearLabel: string;
    /** Compact toolbars can collapse to a search icon on mobile. */
    closeLabel?: string;
    placeholder: string;
    disabled?: boolean;
    className?: string;
}) {
    const id = useId();
    const input = useRef<HTMLInputElement>(null);
    const trigger = useRef<HTMLButtonElement>(null);
    const [expanded, setExpanded] = useState(false);
    const collapsed = Boolean(closeLabel && !expanded && !value);

    useEffect(() => {
        if (disabled) return;
        function shortcut(event: KeyboardEvent) {
            if (
                event.key !== "/" ||
                event.defaultPrevented ||
                event.isComposing ||
                event.ctrlKey ||
                event.metaKey ||
                event.altKey ||
                !(event.target instanceof HTMLElement) ||
                event.target.isContentEditable ||
                event.target.closest(
                    "input, textarea, select, [role=textbox], [role=combobox]",
                ) ||
                document.querySelector(
                    '[aria-modal="true"], [role="dialog"], [role="menu"]',
                )
            )
                return;

            if (trigger.current?.getClientRects().length) {
                event.preventDefault();
                trigger.current.click();
            } else if (input.current?.getClientRects().length) {
                event.preventDefault();
                input.current.focus();
            }
        }
        document.addEventListener("keydown", shortcut);
        return () => document.removeEventListener("keydown", shortcut);
    }, [disabled]);

    function clearOrClose() {
        if (value) {
            onChange("");
            input.current?.focus();
            if (
                !window.matchMedia("(prefers-reduced-motion: reduce)").matches
            ) {
                input.current?.animate(
                    [
                        { opacity: 0.3, filter: "blur(2px)" },
                        { opacity: 1, filter: "blur(0)" },
                    ],
                    { duration: 160, easing: "ease-out" },
                );
            }
        } else if (closeLabel && window.matchMedia("(width < 48rem)").matches) {
            flushSync(() => setExpanded(false));
            trigger.current?.focus();
        } else {
            input.current?.blur();
        }
    }

    return (
        <div
            className={cn(
                "search-field group/search border-input bg-muted/40 hover:border-muted-foreground/40 focus-within:bg-card relative flex h-10 w-full min-w-0 items-center rounded-lg border transition-[background-color,border-color,box-shadow] focus-within:border-emerald-600 focus-within:ring-[3px] focus-within:ring-emerald-500/15 focus-within:hover:border-emerald-600 md:h-[2.375rem] dark:focus-within:border-emerald-400",
                disabled && "opacity-50",
                className,
                collapsed && "max-md:w-10 max-md:shrink-0",
            )}
            onKeyDown={(event) => {
                if (
                    event.key !== "Escape" ||
                    event.nativeEvent.isComposing ||
                    event.target === trigger.current
                )
                    return;
                event.preventDefault();
                event.stopPropagation();
                clearOrClose();
            }}
        >
            <Search
                aria-hidden="true"
                className="text-muted-foreground pointer-events-none absolute left-2.5 size-4 transition-colors group-focus-within/search:text-emerald-600 dark:group-focus-within/search:text-emerald-400"
            />
            {collapsed && (
                <button
                    ref={trigger}
                    type="button"
                    disabled={disabled}
                    aria-label={label}
                    aria-controls={id}
                    aria-expanded={false}
                    aria-keyshortcuts="/"
                    onClick={() => {
                        // Keep focus inside the tap event so mobile keyboards open.
                        flushSync(() => setExpanded(true));
                        input.current?.focus();
                    }}
                    className="ui-action absolute inset-0 rounded-lg md:hidden"
                />
            )}
            <Input
                ref={input}
                id={id}
                type="search"
                disabled={disabled}
                aria-label={label}
                aria-keyshortcuts="/"
                autoComplete="off"
                placeholder={placeholder}
                value={value}
                onChange={(event) => onChange(event.target.value)}
                className={cn(
                    "h-full border-0 bg-transparent pr-10 pl-9 shadow-none focus-visible:ring-0 dark:bg-transparent [&::-webkit-search-cancel-button]:appearance-none",
                    collapsed && "max-md:hidden",
                    expanded &&
                        "motion-safe:max-md:animate-in motion-safe:max-md:fade-in",
                )}
            />
            {!value && !disabled && (
                <kbd
                    aria-hidden="true"
                    className="bg-card text-muted-foreground pointer-events-none absolute right-2 hidden size-5 place-items-center rounded border font-mono text-xs shadow-xs md:grid"
                >
                    /
                </kbd>
            )}
            {(value || (expanded && closeLabel)) && (
                <button
                    type="button"
                    disabled={disabled}
                    aria-label={value ? clearLabel : closeLabel}
                    onClick={clearOrClose}
                    className={cn(
                        "ui-action text-muted-foreground hover:text-foreground absolute right-0 grid size-9 place-items-center rounded-lg",
                        !value && "md:hidden",
                    )}
                >
                    <X
                        aria-hidden="true"
                        className="motion-safe:animate-in motion-safe:zoom-in-75 size-4"
                    />
                </button>
            )}
        </div>
    );
}
