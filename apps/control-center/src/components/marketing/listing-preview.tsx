"use client";

import { useState } from "react";
import { Bell, ChevronLeft, ChevronRight } from "lucide-react";

const examples = [
    { title: "Grey low tops", size: "39", price: 42, market: "France" },
    { title: "Technical shell", size: "M", price: 89, market: "Germany" },
    {
        title: "Canvas work jacket",
        size: "L",
        price: 64,
        market: "Netherlands",
    },
];

export function ListingPreview() {
    const [active, setActive] = useState(1);
    const current = examples[active];
    const move = (offset: number) =>
        setActive(
            (index) => (index + offset + examples.length) % examples.length,
        );

    return (
        <div
            className="mx-auto w-full max-w-[36rem]"
            role="group"
            aria-label="Example listing alerts"
        >
            <div className="preview-deck relative">
                {examples.map((item, index) => {
                    const position =
                        ((index - active + 1 + examples.length) %
                            examples.length) -
                        1;
                    return (
                        <button
                            type="button"
                            key={item.title}
                            className="preview-card bg-card absolute rounded-2xl border p-2 text-left sm:p-3"
                            data-position={position}
                            tabIndex={position === 0 ? -1 : 0}
                            aria-pressed={position === 0}
                            aria-label={`Preview ${item.title}`}
                            onClick={() => setActive(index)}
                        >
                            <span
                                className="sample-photo block aspect-square rounded-xl"
                                style={{
                                    backgroundPosition: `${index * 50}% center`,
                                }}
                            />
                            <span className="flex flex-wrap items-baseline justify-between gap-x-2 px-1 pt-3 pb-1 text-[13px] font-semibold sm:text-base">
                                {item.title}
                                <span>€{item.price}</span>
                            </span>
                            <span className="text-muted-foreground block px-1 pb-1 text-xs">
                                {item.market} · Size {item.size}
                            </span>
                        </button>
                    );
                })}
                <div className="bg-card/95 pointer-events-none absolute top-0 right-[4%] z-10 flex items-center gap-2 rounded-xl border px-3 py-2 text-xs font-medium shadow-lg backdrop-blur-md sm:px-4 sm:py-3 sm:text-sm">
                    <Bell
                        key={active}
                        className="number-pop size-4 text-emerald-700 dark:text-emerald-400"
                    />
                    New match
                </div>
            </div>
            <div className="flex items-center justify-center gap-4">
                <button
                    type="button"
                    aria-label="Previous example"
                    className="ui-action bg-card hover:bg-muted grid size-10 place-items-center rounded-full border"
                    onClick={() => move(-1)}
                >
                    <ChevronLeft className="size-4" />
                </button>
                <span
                    aria-live="polite"
                    className="text-muted-foreground min-w-32 text-center text-xs font-medium tabular-nums"
                >
                    <span className="sr-only">
                        {current.title} €{current.price}.
                    </span>{" "}
                    Example {active + 1} of {examples.length}
                </span>
                <button
                    type="button"
                    aria-label="Next example"
                    className="ui-action bg-card hover:bg-muted grid size-10 place-items-center rounded-full border"
                    onClick={() => move(1)}
                >
                    <ChevronRight className="size-4" />
                </button>
            </div>
        </div>
    );
}
