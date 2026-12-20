"use client";

import * as React from "react";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { cn } from "@/lib/utils";

export const SELECT_CLASS =
    "border-input bg-background dark:bg-input/30 focus-visible:border-ring focus-visible:ring-ring/50 h-9 w-full min-w-0 rounded-md border px-2.5 text-sm shadow-xs outline-none focus-visible:ring-[3px] disabled:opacity-50";

/**
 * A labelled form control. The label and hint are wired to the single child
 * control by id, unless `htmlFor` names a control elsewhere.
 */
export function Field({
    label,
    hint,
    htmlFor,
    className,
    children,
}: {
    label: string;
    hint?: React.ReactNode;
    htmlFor?: string;
    className?: string;
    children: React.ReactElement<{ id?: string; "aria-describedby"?: string }>;
}) {
    const generated = React.useId();
    const childId = children.props.id;
    const id = htmlFor ?? childId ?? generated;
    const hintId = hint ? `${id}-hint` : undefined;
    const control =
        htmlFor || childId
            ? children
            : React.cloneElement(children, { id, "aria-describedby": hintId });
    return (
        <div className={cn("grid min-w-0 content-start gap-1.5", className)}>
            <Label htmlFor={id} className="text-xs font-medium">
                {label}
            </Label>
            {control}
            {hint ? (
                <p id={hintId} className="text-muted-foreground text-[11px] leading-4">
                    {hint}
                </p>
            ) : null}
        </div>
    );
}

export function MoneyInput({
    currency,
    className,
    ...props
}: React.ComponentProps<typeof Input> & { currency: string }) {
    return (
        <div className={cn("relative", className)}>
            <Input inputMode="decimal" autoComplete="off" placeholder="0.00" className="pr-12 tabular-nums" {...props} />
            <span className="text-muted-foreground pointer-events-none absolute inset-y-0 right-3 flex items-center text-xs">
                {currency}
            </span>
        </div>
    );
}

export function NativeSelect({ className, ...props }: React.ComponentProps<"select">) {
    return <select className={cn(SELECT_CLASS, className)} {...props} />;
}

export function SegmentedControl<T extends string>({
    value,
    options,
    onChange,
    label,
    className,
}: {
    value: T;
    options: ReadonlyArray<{ value: T; label: string }>;
    onChange: (value: T) => void;
    label: string;
    className?: string;
}) {
    return (
        <div
            role="group"
            aria-label={label}
            className={cn("border-border/70 bg-card flex flex-wrap gap-0.5 rounded-md border p-0.5", className)}
        >
            {options.map((option) => (
                <button
                    key={option.value}
                    type="button"
                    aria-pressed={value === option.value}
                    onClick={() => onChange(option.value)}
                    className={cn(
                        "focus-visible:ring-ring min-h-8 rounded px-3 py-1 text-[13px] font-medium transition-colors focus-visible:ring-2 focus-visible:outline-none",
                        value === option.value
                            ? "bg-primary text-primary-foreground"
                            : "text-muted-foreground hover:bg-accent hover:text-foreground",
                    )}
                >
                    {option.label}
                </button>
            ))}
        </div>
    );
}

export function ItemThumb({ src, className }: { src: string | null; className?: string }) {
    return (
        <span className={cn("bg-muted block size-10 shrink-0 overflow-hidden rounded-md border", className)}>
            {src ? <img src={src} alt="" loading="lazy" className="h-full w-full object-cover" /> : null}
        </span>
    );
}
