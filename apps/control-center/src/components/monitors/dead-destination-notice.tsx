import { TriangleAlert } from "lucide-react";
import { cn } from "@/lib/utils";

/** Shown while a channel is off because Vintrack found its target gone. */
export function DeadDestinationNotice({
    discord,
    telegram,
    onFix,
    className,
}: {
    discord: boolean;
    telegram: boolean;
    onFix?: () => void;
    className?: string;
}) {
    if (!discord && !telegram) return null;

    return (
        <div
            data-testid="dead-destination-notice"
            className={cn(
                "flex items-start gap-2 text-xs text-amber-800 dark:text-amber-300",
                className,
            )}
        >
            <TriangleAlert className="mt-0.5 size-3.5 shrink-0" aria-hidden />
            <div className="min-w-0 space-y-1">
                {discord && (
                    <p>
                        Discord is off: this webhook no longer exists. Add a new
                        one to get alerts there again.
                    </p>
                )}
                {telegram && (
                    <p>
                        Telegram is off: the chat can&apos;t be reached. Unblock
                        the bot or reconnect, then turn Telegram back on.
                    </p>
                )}
                {onFix && (
                    <button
                        type="button"
                        onClick={onFix}
                        className="font-medium underline underline-offset-2"
                    >
                        Fix notifications
                    </button>
                )}
            </div>
        </div>
    );
}
