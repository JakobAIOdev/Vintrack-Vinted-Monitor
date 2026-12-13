"use client";

import { useState } from "react";
import {
    ChevronRight,
    Footprints,
    LayoutDashboard,
    Mountain,
    Pause,
    Play,
    Radio,
    Shirt,
} from "lucide-react";
import { LogoMark } from "@/components/logo-mark";
import { cn } from "@/lib/utils";
import { examples } from "./example-listings";

const views = [
    { label: "Dashboard", icon: LayoutDashboard },
    { label: "Live Feed", icon: Radio },
] as const;
const icons = [Footprints, Mountain, Shirt];
const total = examples.reduce((sum, item) => sum + item.matches, 0);

export function DashboardPreview() {
    const [view, setView] = useState<"Dashboard" | "Live Feed">("Dashboard");
    const [selected, setSelected] = useState(0);
    const [running, setRunning] = useState(() =>
        examples.map((_, i) => i !== 2),
    );
    const feed = view === "Live Feed";
    const current = examples[selected];

    return (
        <div
            role="group"
            aria-label="Dashboard preview"
            className="bg-card shadow-foreground/10 ring-foreground/5 overflow-hidden rounded-2xl border text-sm shadow-2xl ring-4 sm:ring-8"
        >
            <div className="bg-muted/40 flex items-center justify-between gap-2 border-b px-2 py-2 sm:px-5 sm:py-3">
                <div className="hidden flex-1 items-center gap-2 font-semibold sm:flex">
                    <LogoMark className="bg-sidebar-primary text-sidebar-primary-foreground size-7 rounded-lg font-bold" />
                    Vintrack
                </div>
                <div className="flex items-center gap-1">
                    {views.map(({ label, icon: Icon }) => (
                        <button
                            key={label}
                            type="button"
                            aria-pressed={view === label}
                            onClick={() => setView(label)}
                            className="ui-action hover:bg-muted text-muted-foreground aria-pressed:bg-card aria-pressed:text-foreground aria-pressed:border-border flex min-h-9 items-center gap-1.5 rounded-lg border border-transparent px-2 text-xs font-medium aria-pressed:shadow-xs sm:px-4 sm:text-sm"
                        >
                            <Icon className="size-4 max-[360px]:hidden" />
                            {label}
                        </button>
                    ))}
                </div>
                <span className="text-muted-foreground flex flex-1 items-center justify-end gap-1.5 pr-1 text-xs font-medium">
                    <span className="size-1.5 rounded-full bg-emerald-500" />
                    Demo
                </span>
            </div>
            <div className="grid md:grid-cols-[minmax(0,1fr)_34%] lg:grid-cols-[minmax(0,1fr)_30%]">
                <div className="min-w-0 px-3 py-5 sm:p-6 lg:p-9">
                    <div className="mb-4 flex flex-wrap items-baseline justify-between gap-1 px-1 sm:mb-6">
                        <h2 className="text-lg font-semibold tracking-tight sm:text-2xl">
                            {feed ? "Latest matches" : "Your monitors"}
                        </h2>
                        <span
                            className="text-muted-foreground text-xs tabular-nums sm:text-sm"
                            aria-live="polite"
                        >
                            {feed
                                ? `${total} items found`
                                : `${running.filter(Boolean).length} of ${examples.length} active`}
                        </span>
                    </div>
                    <div className="space-y-2 sm:space-y-3">
                        {examples.map((item, index) => {
                            const Icon = icons[index];
                            const active = selected === index;
                            return (
                                <div
                                    key={item.monitor}
                                    className={cn(
                                        "flex items-center gap-1 rounded-xl border transition-colors",
                                        !feed && "pr-2 sm:pr-4",
                                        active
                                            ? "border-emerald-600/35 bg-emerald-500/5 dark:border-emerald-400/40"
                                            : "hover:bg-muted/50",
                                    )}
                                >
                                    <button
                                        type="button"
                                        aria-pressed={active}
                                        onClick={() => setSelected(index)}
                                        className="flex min-w-0 flex-1 items-center gap-2.5 rounded-xl p-2.5 text-left sm:gap-4 sm:p-4"
                                    >
                                        {feed ? (
                                            <span
                                                aria-hidden="true"
                                                className="sample-photo size-10 shrink-0 rounded-lg sm:size-12"
                                                style={{
                                                    backgroundPosition: `${index * 50}% center`,
                                                }}
                                            />
                                        ) : (
                                            <span
                                                className={cn(
                                                    "grid size-9 shrink-0 place-items-center rounded-lg max-[360px]:hidden sm:size-11",
                                                    active
                                                        ? "bg-emerald-500/10 text-emerald-700 dark:text-emerald-300"
                                                        : "bg-muted text-muted-foreground",
                                                )}
                                            >
                                                <Icon className="size-5" />
                                            </span>
                                        )}
                                        <span className="min-w-0 flex-1">
                                            <span className="block truncate text-[13px] font-semibold sm:text-base">
                                                {feed
                                                    ? item.title
                                                    : item.monitor}
                                            </span>
                                            <span className="text-muted-foreground mt-1 block text-xs sm:text-[13px]">
                                                {item.market} ·{" "}
                                                {feed
                                                    ? `Size ${item.size}`
                                                    : `Max €${item.limit}`}
                                            </span>
                                        </span>
                                        <span
                                            className={cn(
                                                "shrink-0 text-sm font-medium tabular-nums",
                                                !feed &&
                                                    "text-muted-foreground hidden text-xs lg:block",
                                            )}
                                        >
                                            {feed
                                                ? `€${item.price}`
                                                : `${item.matches} matches`}
                                        </span>
                                        {feed && (
                                            <ChevronRight
                                                aria-hidden="true"
                                                className="text-muted-foreground size-4"
                                            />
                                        )}
                                    </button>
                                    {!feed && (
                                        <button
                                            type="button"
                                            aria-label={`${running[index] ? "Pause" : "Start"} ${item.monitor}`}
                                            className="ui-action bg-card hover:bg-muted flex h-9 min-w-9 shrink-0 items-center justify-center gap-1.5 rounded-lg border text-xs font-medium sm:ml-3 sm:w-22"
                                            onClick={() =>
                                                setRunning((states) =>
                                                    states.map((state, i) =>
                                                        i === index
                                                            ? !state
                                                            : state,
                                                    ),
                                                )
                                            }
                                        >
                                            {running[index] ? (
                                                <Pause className="size-3.5" />
                                            ) : (
                                                <Play className="size-3.5 text-emerald-600" />
                                            )}
                                            <span className="hidden sm:inline">
                                                {running[index]
                                                    ? "Pause"
                                                    : "Start"}
                                            </span>
                                        </button>
                                    )}
                                </div>
                            );
                        })}
                    </div>
                </div>
                <div
                    aria-live="polite"
                    className="bg-muted/40 flex items-center gap-4 border-t p-4 md:flex-col md:justify-center md:border-t-0 md:border-l md:p-6"
                >
                    <div
                        key={selected}
                        aria-hidden="true"
                        className="sample-photo motion-safe:animate-in motion-safe:fade-in motion-safe:zoom-in-95 aspect-square w-20 shrink-0 rounded-xl motion-safe:duration-200 md:w-full md:max-w-64"
                        style={{
                            backgroundPosition: `${selected * 50}% center`,
                        }}
                    />
                    <div className="w-full max-w-64 min-w-0">
                        <p className="eyebrow">
                            {feed ? current.monitor : "Latest match"}
                        </p>
                        <div className="mt-1 flex flex-wrap items-baseline justify-between gap-x-2 font-semibold sm:text-base">
                            <span>{current.title}</span>
                            <span>€{current.price}</span>
                        </div>
                        <p className="text-muted-foreground mt-1 text-xs">
                            {current.market} · Size {current.size}
                        </p>
                    </div>
                </div>
            </div>
        </div>
    );
}
