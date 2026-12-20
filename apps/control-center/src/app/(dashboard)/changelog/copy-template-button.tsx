"use client";

import { useEffect, useState } from "react";
import { Check, Copy } from "lucide-react";
import { toast } from "sonner";

export function CopyTemplateButton({
    text,
    label,
}: {
    text: string;
    label: string;
}) {
    const [copied, setCopied] = useState(false);

    useEffect(() => {
        if (!copied) return;
        const timer = window.setTimeout(() => setCopied(false), 2000);
        return () => window.clearTimeout(timer);
    }, [copied]);

    async function copy() {
        try {
            await navigator.clipboard.writeText(text);
            setCopied(true);
        } catch {
            toast.error(
                "Could not copy. Write your report straight in Discord.",
            );
        }
    }

    const Icon = copied ? Check : Copy;
    return (
        <button
            type="button"
            onClick={copy}
            className="ui-action bg-background hover:bg-accent inline-flex min-h-9 items-center gap-2 rounded-lg border px-3 text-sm font-medium transition-colors"
        >
            <Icon aria-hidden="true" className="size-4" />
            <span aria-live="polite">{copied ? "Copied" : label}</span>
        </button>
    );
}
