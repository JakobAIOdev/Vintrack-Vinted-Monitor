"use client";

import { useState } from "react";
import {
    Bell,
    LayoutDashboard,
    Pause,
    Play,
    Radio,
    Package,
    Search,
} from "lucide-react";
import { LogoMark } from "@/components/logo-mark";
import { examples } from "./example-listings";

const views = [
    { label: "Dashboard", icon: LayoutDashboard },
    { label: "Live Feed", icon: Radio },
];
const total = examples.reduce((sum, item) => sum + item.matches, 0);

export function DashboardPreview() {
    const [feed, setFeed] = useState(false);
    const [running, setRunning] = useState([true, true, false]);
    const active = running.filter(Boolean).length;
    return (
        <div
            role="group"
            aria-label="Dashboard preview"
            className="bg-background shadow-foreground/10 grid overflow-hidden rounded-2xl border text-sm shadow-xl md:grid-cols-[11rem_1fr]"
        >
            <div className="bg-sidebar border-b p-2 md:border-r md:border-b-0 md:p-3">
                <div className="mb-6 hidden items-center gap-2 p-2 font-semibold md:flex">
                    <LogoMark className="bg-sidebar-primary text-sidebar-primary-foreground size-7 rounded-lg font-bold" />{" "}
                    Vintrack
                </div>
                <div className="flex gap-1 md:flex-col">
                    {views.map(({ label, icon: Icon }, index) => (
                        <button
                            key={label}
                            type="button"
                            aria-pressed={feed === (index === 1)}
                            onClick={() => setFeed(index === 1)}
                            className="ui-action hover:bg-muted text-muted-foreground aria-pressed:bg-sidebar-accent aria-pressed:text-sidebar-accent-foreground flex min-h-10 flex-1 items-center justify-center gap-2 rounded-lg px-2 text-xs font-medium md:justify-start md:px-3 md:text-sm"
                        >
                            <Icon className="size-4" />
                            {label}
                        </button>
                    ))}
                </div>
            </div>
            <div className="min-w-0">
                <div className="bg-card hidden items-center justify-between border-b px-6 py-3 text-xs font-medium md:flex">
                    {feed ? "Live Feed" : "Dashboard"}
                    <span className="text-muted-foreground flex items-center gap-2">
                        <span className="size-2 rounded-full bg-emerald-500" />
                        Demo
                    </span>
                </div>
                <div className="space-y-4 p-3 sm:p-6">
                    <h3 className="text-xl font-semibold tracking-tight">
                        {feed ? "Latest matches" : "Your monitors"}
                    </h3>
                    <div
                        aria-live="polite"
                        className="bg-card grid grid-cols-2 gap-y-3 rounded-xl border py-3 sm:grid-cols-4"
                    >
                        {[
                            [examples.length, "monitors"],
                            [active, "active"],
                            [examples.length - active, "paused"],
                            [total, "items found"],
                        ].map(([value, label]) => (
                            <div
                                key={label}
                                className="border-l px-3 first:border-l-0 odd:max-sm:border-l-0 sm:px-5"
                            >
                                <strong
                                    key={value}
                                    className="number-pop block text-lg font-semibold tabular-nums"
                                >
                                    {value}
                                </strong>
                                <span className="text-muted-foreground text-xs">
                                    {label}
                                </span>
                            </div>
                        ))}
                    </div>
                    <div className="grid gap-3 lg:grid-cols-3">
                        {examples.map((item, index) => (
                            <div
                                key={item.monitor}
                                className="surface bg-card min-w-0 rounded-xl border"
                            >
                                {feed ? (
                                    <div className="flex items-center gap-3 p-3 lg:block">
                                        <div
                                            aria-hidden="true"
                                            className="sample-photo size-20 shrink-0 rounded-lg lg:mx-auto lg:mb-3 lg:size-32"
                                            style={{
                                                backgroundPosition: `${index * 50}% center`,
                                            }}
                                        />
                                        <div>
                                            <p className="font-semibold">
                                                €{item.price}
                                            </p>
                                            <p>{item.title}</p>
                                            <p className="text-muted-foreground mt-1 text-xs">
                                                {item.market} · Size {item.size}
                                            </p>
                                        </div>
                                    </div>
                                ) : (
                                    <>
                                        <div className="space-y-2 p-3.5">
                                            <p className="font-semibold">
                                                {item.monitor}
                                            </p>
                                            <p className="text-muted-foreground flex items-center gap-2 text-xs">
                                                <Search className="size-3.5" />
                                                {item.title}
                                            </p>
                                            <p className="text-muted-foreground text-xs">
                                                {item.market} · Max €
                                                {item.limit}
                                            </p>
                                        </div>
                                        <div className="text-muted-foreground flex items-center gap-2 border-y px-3.5 py-3 text-xs">
                                            <Package className="size-3.5" />
                                            {item.matches} items found
                                            <Bell className="ml-auto size-3.5" />
                                            {index === 1
                                                ? "Telegram"
                                                : "Discord"}
                                        </div>
                                        <div className="flex items-center justify-between p-2.5 text-xs">
                                            <button
                                                type="button"
                                                aria-label={`${running[index] ? "Pause" : "Start"} ${item.monitor}`}
                                                className="ui-action bg-muted/50 hover:bg-muted flex min-h-9 items-center gap-2 rounded-lg border px-3 font-medium"
                                                onClick={() =>
                                                    setRunning((states) =>
                                                        states.map(
                                                            (state, i) =>
                                                                i === index
                                                                    ? !state
                                                                    : state,
                                                        ),
                                                    )
                                                }
                                            >
                                                {running[index] ? (
                                                    <>
                                                        <Pause className="size-3" />
                                                        Pause
                                                    </>
                                                ) : (
                                                    <>
                                                        <Play className="size-3" />
                                                        Start
                                                    </>
                                                )}
                                            </button>
                                            <span
                                                className={
                                                    running[index]
                                                        ? "pr-1 text-emerald-700 dark:text-emerald-400"
                                                        : "text-muted-foreground pr-1"
                                                }
                                            >
                                                {running[index]
                                                    ? "● Running"
                                                    : "Paused"}
                                            </span>
                                        </div>
                                    </>
                                )}
                            </div>
                        ))}
                    </div>
                </div>
            </div>
        </div>
    );
}
