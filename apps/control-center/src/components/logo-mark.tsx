export function LogoMark({ className = "" }: { className?: string }) {
    return (
        <span
            aria-hidden="true"
            className={`bg-foreground text-background inline-flex shrink-0 items-center justify-center rounded-lg shadow-sm ${className}`}
        >
            <svg viewBox="0 0 64 64" className="size-full" fill="currentColor">
                <path d="M16 15h10l6 23 6-23h10L38 49H26L16 15Z" />
            </svg>
        </span>
    );
}
