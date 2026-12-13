import Link from "next/link";
import { ArrowRight, type LucideIcon } from "lucide-react";
import { Button } from "@/components/ui/button";

export function LinkAccountPrompt({
    title,
    icon: Icon,
    description,
}: {
    title: string;
    icon: LucideIcon;
    description: string;
}) {
    return (
        <div className="space-y-5">
            <h1 className="text-2xl font-semibold tracking-tight">{title}</h1>
            <section className="surface bg-card flex flex-col items-center rounded-2xl border px-5 py-16 text-center sm:py-24">
                <div className="mb-5 grid size-14 place-items-center rounded-2xl bg-emerald-500/10 text-emerald-700 dark:text-emerald-400">
                    <Icon className="size-6" />
                </div>
                <h2 className="text-xl font-semibold tracking-tight">
                    Connect your Vinted account
                </h2>
                <p className="text-muted-foreground mt-2 max-w-sm text-sm leading-6">
                    {description}
                </p>
                <Button asChild className="ui-icon-shift mt-6">
                    <Link href="/account">
                        Go to Account Settings <ArrowRight />
                    </Link>
                </Button>
                <Link
                    href="/guide/account#link-account"
                    className="text-muted-foreground hover:text-foreground mt-4 text-sm underline underline-offset-4"
                >
                    Account linking guide
                </Link>
            </section>
        </div>
    );
}
