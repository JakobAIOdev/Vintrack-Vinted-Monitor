"use client";

import { useCallback, useEffect, useId, useState } from "react";
import { toast } from "sonner";
import Image from "next/image";
import {
    AppWindow,
    ArrowRight,
    Gauge,
    HeartOff,
    LoaderCircle,
    RotateCcw,
    Trash2,
    TriangleAlert,
} from "lucide-react";
import { Button } from "@/components/ui/button";
import {
    Card,
    CardContent,
    CardDescription,
    CardHeader,
    CardTitle,
} from "@/components/ui/card";
import {
    Dialog,
    DialogContent,
    DialogDescription,
    DialogFooter,
    DialogHeader,
    DialogTitle,
} from "@/components/ui/dialog";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import {
    detectRelistExtension,
    runRelistStepViaExtension,
    type RelistStepPayload,
} from "@/lib/vintrack-extension";

export type RelistJob = {
    id: number;
    source_item_id: number;
    new_item_id?: number;
    stage: "snapshotted" | "deleted" | "completed" | "discarded";
    error_code?: string;
    title: string;
    attempts: number;
    running: boolean;
    created_at: string;
};

type RelistAnswer = { job?: RelistJob; error?: string; code?: string };

type RelistStep = {
    step: "delete" | "create" | "done" | "blocked";
    job?: RelistJob;
    domain?: string;
    account_id?: number;
    source_item_id?: number;
    item?: Record<string, unknown>;
    photos?: { content_type: string; data: string }[];
    error?: string;
};

// The same pause the server run keeps between the delete and the upload.
const PAUSE_AFTER_DELETE_MS = 3000;

const EXTENSION_MISSING =
    "Relisting runs in your browser. Connect the Vintrack extension (0.4.6 or later) in Account, keep a Vinted tab open, then try again.";

async function readAnswer<T>(res: Response) {
    return (await res.json().catch(() => ({}))) as T & {
        error?: string;
    };
}

// Runs the job's remaining steps in the member's Vinted tab. Each step is
// claimed from Vintrack, run once by the extension and reported back before
// the next one starts.
async function runInBrowser(
    jobId: number,
): Promise<{ job?: RelistJob; error?: string }> {
    // At most: delete, upload, and the claim that reports the outcome.
    for (let round = 0; round < 3; round += 1) {
        const claim = await fetch(`/api/items/relist/${jobId}/browser/claim`, {
            method: "POST",
        });
        const step = await readAnswer<RelistStep>(claim);
        if (!claim.ok) return { error: step.error };
        if (step.step === "done" || step.step === "blocked")
            return { job: step.job };

        const payload: RelistStepPayload = {
            step: step.step,
            domain: step.domain || "",
            accountId: step.account_id || 0,
            sourceItemId: step.source_item_id || 0,
            ...(step.step === "create"
                ? { item: step.item, photos: step.photos }
                : {}),
        };
        const result = await runRelistStepViaExtension(payload);
        const report = result?.ok
            ? {
                  step: step.step,
                  ok: true,
                  ...(step.step === "create"
                      ? { new_item_id: result.newItemId }
                      : {}),
              }
            : {
                  step: step.step,
                  ok: false,
                  // No answer after an upload may still mean a new listing.
                  error_code:
                      result?.code ||
                      (step.step === "create" ? "uncertain" : "network"),
              };
        const res = await fetch(`/api/items/relist/${jobId}/browser/report`, {
            method: "POST",
            headers: { "Content-Type": "application/json" },
            body: JSON.stringify(report),
        });
        const answer = await readAnswer<RelistAnswer>(res);
        if (!res.ok) return { error: answer.error };
        if (!report.ok || answer.job?.stage !== "deleted")
            return { job: answer.job };
        await new Promise((resolve) =>
            window.setTimeout(resolve, PAUSE_AFTER_DELETE_MS),
        );
    }
    return {};
}

const OPEN_STAGES = new Set<RelistJob["stage"]>(["snapshotted", "deleted"]);

export function isOpenRelist(job: RelistJob) {
    return OPEN_STAGES.has(job.stage);
}

function relistProblem(code?: string) {
    switch (code) {
        case "challenge":
            return "Vinted asked for a security check. Open Vinted in this browser, complete it there, then retry.";
        case "session":
            return "Sign in to Vinted in this browser with the linked account, then retry.";
        case "rate_limited":
            return "Vinted is rate limiting this account. Retry later.";
        case "denied":
            return "Vinted declined the request from the server. Retry later.";
        case "rejected":
            return "Vinted rejected the listing data.";
        case "not_relistable":
            return "The listing can no longer be relisted. It may have sold, been reserved or changed.";
        case "network":
            return "Vinted did not answer. Keep a Vinted tab open in this browser, then retry.";
        case "uncertain":
            return "Vinted may already have created the listing. Retry checks your listings before uploading again.";
        case "account_changed":
            return "This relist belongs to a different linked Vinted account.";
        default:
            return "The relist did not finish. Retry.";
    }
}

export type Relisted = { sourceId: number; newId: number; price?: string };

export function useRelists(
    enabled: boolean,
    onRelisted: (relisted?: Relisted) => void,
) {
    const [jobs, setJobs] = useState<RelistJob[]>([]);
    const [pending, setPending] = useState<number | null>(null);

    const loadJobs = useCallback(async () => {
        if (!enabled) return;
        try {
            const res = await fetch("/api/items/relist", { cache: "no-store" });
            const data = (await res.json()) as {
                jobs?: RelistJob[];
                error?: string;
            };
            if (!res.ok)
                throw new Error(data.error || "Failed to load relists");
            setJobs(data.jobs || []);
        } catch (error) {
            console.error(error);
        }
    }, [enabled]);

    useEffect(() => {
        void loadJobs();
    }, [loadJobs]);

    const settle = useCallback(
        async (
            outcome: { job?: RelistJob; error?: string },
            price?: string,
        ) => {
            const job = outcome.job;
            if (job?.stage === "completed") {
                toast.success(`“${job.title}” was relisted.`);
                onRelisted(
                    job.new_item_id
                        ? {
                              sourceId: job.source_item_id,
                              newId: job.new_item_id,
                              price,
                          }
                        : undefined,
                );
            } else if (job && isOpenRelist(job)) {
                toast.error(
                    job.stage === "deleted"
                        ? `“${job.title}” was deleted but not uploaded again yet. ${relistProblem(job.error_code)}`
                        : relistProblem(job.error_code),
                );
                if (job.stage === "deleted") onRelisted();
            } else {
                toast.error(outcome.error || "The relist did not finish.");
            }
            await loadJobs();
        },
        [loadJobs, onRelisted],
    );

    const run = useCallback(
        async (
            itemId: number,
            begin: () => Promise<number | { error?: string }>,
            deleted = false,
            price?: string,
        ) => {
            setPending(itemId);
            try {
                if (!(await detectRelistExtension())) {
                    toast.error(
                        `${EXTENSION_MISSING} ${deleted ? "The listing stays saved here." : "Nothing was deleted."}`,
                    );
                    return;
                }
                const jobId = await begin();
                if (typeof jobId !== "number") {
                    await settle(jobId);
                    return;
                }
                await settle(await runInBrowser(jobId), price);
            } catch {
                toast.error(
                    "The relist did not answer. Reload to see its state.",
                );
                await loadJobs();
            } finally {
                setPending(null);
            }
        },
        [loadJobs, settle],
    );

    const start = useCallback(
        (itemId: number, price?: string) =>
            run(
                itemId,
                async () => {
                    // Saves the listing and its photos; nothing is deleted yet.
                    const res = await fetch("/api/items/relist", {
                        method: "POST",
                        headers: { "Content-Type": "application/json" },
                        body: JSON.stringify({
                            item_id: itemId,
                            executor: "browser",
                            ...(price ? { price } : {}),
                        }),
                    });
                    const data = await readAnswer<RelistAnswer>(res);
                    if (!res.ok || !data.job) return { error: data.error };
                    return data.job.id;
                },
                false,
                price,
            ),
        [run],
    );

    const retry = useCallback(
        (job: RelistJob) =>
            run(
                job.source_item_id,
                async () => job.id,
                job.stage === "deleted",
            ),
        [run],
    );

    const discard = useCallback(
        async (job: RelistJob) => {
            const res = await fetch(`/api/items/relist/${job.id}`, {
                method: "DELETE",
            });
            if (!res.ok) {
                const data = (await res
                    .json()
                    .catch(() => ({}))) as RelistAnswer;
                toast.error(data.error || "The relist could not be discarded.");
            }
            await loadJobs();
        },
        [loadJobs],
    );

    return { jobs, pending, start, retry, discard, reload: loadJobs };
}

const PRICE_STEPS = [5, 10, 15, 20];
const PRICE_PATTERN = /^[0-9]{1,6}(\.[0-9]{1,2})?$/;

export type RelistTarget = {
    title: string;
    brand?: string;
    size?: string;
    price?: { amount: string; currency_code: string };
    photos?: Array<{ url?: string }>;
};

const RELIST_NOTES = [
    { icon: HeartOff, text: "Likes, views and chats do not carry over" },
    {
        icon: AppWindow,
        text: "Keep a Vinted tab open in this browser, signed in to the linked account",
    },
    {
        icon: RotateCcw,
        text: "If the upload stops, the listing stays saved here to retry",
    },
    {
        icon: Gauge,
        text: "Up to 20 relists a day. Relisting often can get an account restricted",
    },
];

function toCents(amount: string) {
    const parsed = Number(amount);
    return Number.isFinite(parsed) ? Math.round(parsed * 100) : NaN;
}

function centsToAmount(cents: number) {
    return (cents / 100).toFixed(2);
}

// Accepts "12,5" as well as "12.50"; returns the amount sent to Vintrack, or
// null if it is not a positive price with at most two decimals.
export function parseRelistPrice(input: string) {
    const value = input.trim().replace(",", ".");
    if (!PRICE_PATTERN.test(value)) return null;
    const cents = toCents(value);
    return cents > 0 ? centsToAmount(cents) : null;
}

function formatPrice(cents: number, currency: string) {
    try {
        return new Intl.NumberFormat("de-DE", {
            style: "currency",
            currency: currency || "EUR",
        }).format(cents / 100);
    } catch {
        return `${centsToAmount(cents)} ${currency}`;
    }
}

export function RelistDialog({
    target,
    onCancel,
    onConfirm,
}: {
    target: RelistTarget | null;
    onCancel: () => void;
    // price is set only when it differs from the current one.
    onConfirm: (price?: string) => void;
}) {
    const inputId = useId();
    const currency = target?.price?.currency_code || "EUR";
    const originalCents = toCents(target?.price?.amount ?? "");
    const hasPrice = Number.isFinite(originalCents) && originalCents > 0;
    const [input, setInput] = useState(
        hasPrice ? centsToAmount(originalCents) : "",
    );
    const parsed = parseRelistPrice(input);
    const parsedCents = parsed === null ? NaN : toCents(parsed);
    const changed = parsed !== null && parsedCents !== originalCents;
    const invalid = input.trim() !== "" && parsed === null;
    const image = target?.photos?.[0]?.url;
    const meta = [target?.brand, target?.size].filter(Boolean).join(" · ");
    const options = [
        { label: "Same", cents: originalCents },
        ...PRICE_STEPS.map((percent) => ({
            label: `−${percent} %`,
            cents: Math.max(
                1,
                Math.round((originalCents * (100 - percent)) / 100),
            ),
        })),
    ];

    return (
        <Dialog
            open={target !== null}
            onOpenChange={(open) => {
                if (!open) onCancel();
            }}
        >
            <DialogContent className="gap-0 overflow-hidden p-0 sm:max-w-md">
                <DialogHeader className="px-6 pt-6 pr-12">
                    <DialogTitle>Relist listing</DialogTitle>
                    <DialogDescription>
                        Your Vinted tab deletes it and uploads it again, so it
                        shows up among the newest listings.
                    </DialogDescription>
                </DialogHeader>

                <div className="bg-muted/40 mx-6 mt-5 flex items-center gap-3 rounded-xl border p-3">
                    <div className="bg-muted size-16 shrink-0 overflow-hidden rounded-lg">
                        {image ? (
                            <Image
                                src={image}
                                alt=""
                                width={64}
                                height={64}
                                className="h-full w-full object-cover"
                            />
                        ) : null}
                    </div>
                    <div className="min-w-0 flex-1">
                        <p className="line-clamp-2 text-sm font-medium">
                            {target?.title}
                        </p>
                        {meta ? (
                            <p className="text-muted-foreground mt-0.5 truncate text-xs">
                                {meta}
                            </p>
                        ) : null}
                        {hasPrice ? (
                            <p className="mt-1.5 flex items-center gap-1.5 text-sm tabular-nums">
                                {changed ? (
                                    <>
                                        <span className="text-muted-foreground line-through">
                                            {formatPrice(
                                                originalCents,
                                                currency,
                                            )}
                                        </span>
                                        <ArrowRight className="text-muted-foreground size-3.5" />
                                        <span className="font-medium">
                                            {formatPrice(parsedCents, currency)}
                                        </span>
                                    </>
                                ) : (
                                    <span className="text-muted-foreground">
                                        {formatPrice(originalCents, currency)}
                                    </span>
                                )}
                            </p>
                        ) : null}
                    </div>
                </div>

                {hasPrice ? (
                    <div className="space-y-2 px-6 pt-5">
                        <Label htmlFor={inputId}>New price</Label>
                        <div className="relative">
                            <Input
                                id={inputId}
                                inputMode="decimal"
                                autoComplete="off"
                                value={input}
                                aria-invalid={invalid}
                                onChange={(event) =>
                                    setInput(event.target.value)
                                }
                                className="h-10 pr-14 text-base tabular-nums"
                            />
                            <span className="text-muted-foreground pointer-events-none absolute inset-y-0 right-3 flex items-center text-sm">
                                {currency}
                            </span>
                        </div>
                        <div
                            role="group"
                            aria-label="Price change"
                            className="bg-muted grid grid-cols-5 gap-1 rounded-lg p-1"
                        >
                            {options.map((option) => {
                                const active = parsedCents === option.cents;
                                return (
                                    <button
                                        key={option.label}
                                        type="button"
                                        aria-pressed={active}
                                        onClick={() =>
                                            setInput(
                                                centsToAmount(option.cents),
                                            )
                                        }
                                        className={
                                            active
                                                ? "bg-background text-foreground focus-visible:ring-ring/50 h-8 rounded-md text-xs font-medium tabular-nums shadow-sm outline-none focus-visible:ring-[3px]"
                                                : "text-muted-foreground hover:text-foreground focus-visible:ring-ring/50 h-8 rounded-md text-xs font-medium tabular-nums transition-colors outline-none focus-visible:ring-[3px]"
                                        }
                                    >
                                        {option.label}
                                    </button>
                                );
                            })}
                        </div>
                        {invalid ? (
                            <p className="text-destructive text-xs">
                                Enter a price above zero with at most two
                                decimals
                            </p>
                        ) : null}
                    </div>
                ) : null}

                <ul className="space-y-2.5 px-6 pt-5">
                    {RELIST_NOTES.map(({ icon: Icon, text }) => (
                        <li
                            key={text}
                            className="text-muted-foreground flex gap-2.5 text-sm"
                        >
                            <Icon className="mt-0.5 size-4 shrink-0" />
                            <span>{text}</span>
                        </li>
                    ))}
                </ul>

                <DialogFooter className="bg-muted/30 mt-6 border-t px-6 py-4">
                    <Button variant="outline" onClick={onCancel}>
                        Cancel
                    </Button>
                    <Button
                        disabled={hasPrice && parsed === null}
                        className="tabular-nums"
                        onClick={() =>
                            onConfirm(
                                changed ? (parsed ?? undefined) : undefined,
                            )
                        }
                    >
                        {changed
                            ? `Relist for ${formatPrice(parsedCents, currency)}`
                            : "Delete and relist"}
                    </Button>
                </DialogFooter>
            </DialogContent>
        </Dialog>
    );
}

export function OpenRelists({
    jobs,
    pending,
    onRetry,
    onDiscard,
}: {
    jobs: RelistJob[];
    pending: number | null;
    onRetry: (job: RelistJob) => void;
    onDiscard: (job: RelistJob) => void;
}) {
    const open = jobs.filter(isOpenRelist);
    if (open.length === 0) return null;

    return (
        <Card className="overflow-hidden py-0">
            <CardHeader className="border-b py-5">
                <CardTitle>Unfinished relists</CardTitle>
                <CardDescription>
                    Each listing is saved with its photos until it is uploaded
                    again.
                </CardDescription>
            </CardHeader>
            <CardContent className="divide-y p-0">
                {open.map((job) => {
                    const deleted = job.stage === "deleted";
                    const busy = job.running || pending === job.source_item_id;
                    return (
                        <div
                            key={job.id}
                            className="flex flex-col gap-3 p-4 sm:flex-row sm:items-center sm:justify-between"
                        >
                            <div className="min-w-0">
                                <p className="truncate font-medium">
                                    {job.title}
                                </p>
                                <p className="text-muted-foreground mt-0.5 flex items-start gap-1.5 text-xs">
                                    {deleted ? (
                                        <TriangleAlert className="text-destructive mt-px size-3.5 shrink-0" />
                                    ) : null}
                                    <span>
                                        {deleted
                                            ? "Deleted on Vinted, not uploaded again yet. "
                                            : "Still live on Vinted. "}
                                        {busy
                                            ? "Running…"
                                            : relistProblem(job.error_code)}
                                    </span>
                                </p>
                            </div>
                            <div className="flex shrink-0 gap-2">
                                {!deleted ? (
                                    <Button
                                        variant="ghost"
                                        size="sm"
                                        disabled={busy}
                                        onClick={() => onDiscard(job)}
                                    >
                                        <Trash2 className="h-3.5 w-3.5" />
                                        Discard
                                    </Button>
                                ) : null}
                                <Button
                                    variant="outline"
                                    size="sm"
                                    disabled={busy}
                                    onClick={() => onRetry(job)}
                                >
                                    {busy ? (
                                        <LoaderCircle className="h-3.5 w-3.5 animate-spin" />
                                    ) : (
                                        <RotateCcw className="h-3.5 w-3.5" />
                                    )}
                                    Retry
                                </Button>
                            </div>
                        </div>
                    );
                })}
            </CardContent>
        </Card>
    );
}
