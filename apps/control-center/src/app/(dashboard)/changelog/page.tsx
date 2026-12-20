import Link from "next/link";
import { redirect } from "next/navigation";
import { ArrowRight, Bug, Lightbulb, MessageCircle } from "lucide-react";
import { auth } from "@/auth";
import { db } from "@/lib/db";
import { getFeatureCapabilities } from "@/lib/features.server";
import {
    CHANGELOG,
    DISCORD_BUG_CHANNEL_URL,
    DISCORD_INVITE_URL,
    bugReportTemplate,
    featureRequestTemplate,
    visibleChangelog,
    type ChangeKind,
} from "@/lib/changelog";
import { cn } from "@/lib/utils";
import { Button } from "@/components/ui/button";
import { CopyTemplateButton } from "./copy-template-button";

export const dynamic = "force-dynamic";

const kindLabel: Record<ChangeKind, string> = {
    new: "New",
    improved: "Improved",
    fixed: "Fixed",
};

const kindStyle: Record<ChangeKind, string> = {
    new: "bg-emerald-500/10 text-emerald-800 dark:text-emerald-300",
    improved: "bg-blue-500/10 text-blue-800 dark:text-blue-300",
    fixed: "bg-amber-500/10 text-amber-800 dark:text-amber-300",
};

const dateFormat = new Intl.DateTimeFormat("en-US", {
    month: "short",
    day: "numeric",
    year: "numeric",
    timeZone: "UTC",
});

export default async function ChangelogPage() {
    const session = await auth();
    if (!session?.user?.id) redirect("/login");

    const dbUser = await db.user.findUnique({
        where: { id: session.user.id },
        select: { role: true, checkout_enabled: true },
    });
    const features = await getFeatureCapabilities(
        dbUser?.role ?? "free",
        dbUser?.checkout_enabled === true,
    );
    const releases = visibleChangelog(CHANGELOG, features);
    const version = process.env.NEXT_PUBLIC_APP_VERSION;

    return (
        <div className="mx-auto max-w-4xl space-y-8">
            <header>
                <h1 className="text-2xl font-semibold tracking-tight">
                    What&apos;s new
                </h1>
                <p className="text-muted-foreground mt-1 text-sm">
                    New features and fixes in Vintrack, newest first. You are on
                    v{version}.
                </p>
            </header>

            <section
                aria-labelledby="feedback-heading"
                className="bg-card rounded-xl border p-5"
            >
                <div className="flex flex-col justify-between gap-4 sm:flex-row sm:items-start">
                    <div className="max-w-xl">
                        <h2
                            id="feedback-heading"
                            className="text-base font-semibold"
                        >
                            Found a bug or missing something?
                        </h2>
                        <p className="text-muted-foreground mt-1 text-sm leading-6">
                            Tell us in the Vintrack Discord. Copy a template,
                            fill in the blanks and post it. A screenshot helps
                            most, but hide your personal details first. Not on
                            the server yet? Join it first.
                        </p>
                    </div>
                    <Button asChild className="shrink-0">
                        <a
                            href={DISCORD_INVITE_URL}
                            target="_blank"
                            rel="noopener noreferrer"
                        >
                            <MessageCircle
                                aria-hidden="true"
                                className="size-4"
                            />
                            Join Discord
                        </a>
                    </Button>
                </div>
                <div className="mt-5 grid gap-3 sm:grid-cols-2">
                    <div className="bg-muted/40 rounded-lg p-3 sm:p-4">
                        <p className="flex items-center gap-2 text-sm font-medium">
                            <Bug aria-hidden="true" className="size-4" />
                            Bug report
                        </p>
                        <p className="text-muted-foreground mt-1 hidden text-sm leading-6 sm:block">
                            What you did, what you expected and what happened.
                            Your version is filled in for you.
                        </p>
                        <div className="mt-3 flex flex-wrap items-center gap-x-4 gap-y-2">
                            <CopyTemplateButton
                                text={bugReportTemplate(version)}
                                label="Copy bug report"
                            />
                            <a
                                href={DISCORD_BUG_CHANNEL_URL}
                                target="_blank"
                                rel="noopener noreferrer"
                                className="inline-flex min-h-9 items-center gap-1.5 text-sm font-medium underline-offset-4 hover:underline"
                            >
                                Open bug channel
                                <ArrowRight
                                    aria-hidden="true"
                                    className="size-3.5"
                                />
                            </a>
                        </div>
                    </div>
                    <div className="bg-muted/40 rounded-lg p-3 sm:p-4">
                        <p className="flex items-center gap-2 text-sm font-medium">
                            <Lightbulb aria-hidden="true" className="size-4" />
                            Feature request
                        </p>
                        <p className="text-muted-foreground mt-1 hidden text-sm leading-6 sm:block">
                            What you want to do and why. The why helps us build
                            the right thing.
                        </p>
                        <div className="mt-3">
                            <CopyTemplateButton
                                text={featureRequestTemplate()}
                                label="Copy feature request"
                            />
                        </div>
                    </div>
                </div>
            </section>

            <ol className="space-y-10" aria-label="Releases">
                {releases.map((release) => (
                    <li
                        key={release.id}
                        className="grid gap-3 sm:grid-cols-[9rem_1fr] sm:gap-8"
                    >
                        <div className="text-sm sm:pt-0.5">
                            <time
                                dateTime={release.date}
                                className="font-medium"
                            >
                                {dateFormat.format(new Date(release.date))}
                            </time>
                            <p className="text-muted-foreground mt-0.5 text-xs">
                                {release.versions}
                            </p>
                        </div>
                        <div>
                            <h2 className="text-lg font-semibold tracking-tight">
                                {release.title}
                            </h2>
                            <ul className="mt-3 divide-y rounded-xl border">
                                {release.items.map((item) => (
                                    <li key={item.title} className="p-4">
                                        <div className="flex flex-wrap items-center gap-2">
                                            <span
                                                className={cn(
                                                    "rounded-full px-2 py-0.5 text-[11px] font-medium",
                                                    kindStyle[item.kind],
                                                )}
                                            >
                                                {kindLabel[item.kind]}
                                            </span>
                                            <h3 className="text-sm font-medium">
                                                {item.title}
                                            </h3>
                                        </div>
                                        <p className="text-muted-foreground mt-1.5 text-sm leading-6">
                                            {item.description}
                                        </p>
                                        {item.link && (
                                            <Link
                                                href={item.link.href}
                                                className="mt-2 inline-flex min-h-9 items-center gap-1.5 text-sm font-medium underline-offset-4 hover:underline"
                                            >
                                                {item.link.label}
                                                <ArrowRight
                                                    aria-hidden="true"
                                                    className="size-3.5"
                                                />
                                            </Link>
                                        )}
                                    </li>
                                ))}
                            </ul>
                        </div>
                    </li>
                ))}
            </ol>
        </div>
    );
}
