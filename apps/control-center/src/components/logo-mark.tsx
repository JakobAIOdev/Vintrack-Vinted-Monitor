import { cn } from "@/lib/utils";

export function LogoMark({ className }: { className?: string }) {
    return (
        <span
            aria-hidden="true"
            className={cn(
                "bg-foreground text-background inline-flex shrink-0 items-center justify-center rounded-md text-xs font-semibold shadow-sm",
                className,
            )}
        >
            V
        </span>
    );
}
