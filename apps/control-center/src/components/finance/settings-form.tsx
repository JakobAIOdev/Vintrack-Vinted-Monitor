"use client";

import { useState, useTransition } from "react";
import { useRouter } from "next/navigation";
import { Loader2 } from "lucide-react";
import { toast } from "sonner";
import { saveFinanceSettings } from "@/actions/finance";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Switch } from "@/components/ui/switch";
import {
    FINANCE_CURRENCIES,
    FINANCE_PLATFORMS,
    PLATFORM_LABELS,
} from "@/lib/finance/constants";
import type { FinanceSettingsView } from "@/lib/finance/finance.server";
import { minorToInput } from "@/lib/finance/money";
import { Field, MoneyInput, NativeSelect } from "./fields";

const TIME_ZONES = [
    "Europe/Berlin",
    "Europe/Vienna",
    "Europe/Zurich",
    "Europe/London",
    "Europe/Dublin",
    "Europe/Paris",
    "Europe/Brussels",
    "Europe/Amsterdam",
    "Europe/Luxembourg",
    "Europe/Madrid",
    "Europe/Lisbon",
    "Europe/Rome",
    "Europe/Warsaw",
    "Europe/Prague",
    "Europe/Bratislava",
    "Europe/Budapest",
    "Europe/Bucharest",
    "Europe/Vilnius",
    "Europe/Stockholm",
    "Europe/Copenhagen",
    "Europe/Helsinki",
    "Europe/Zagreb",
    "Europe/Ljubljana",
    "Europe/Athens",
    "America/New_York",
    "America/Chicago",
    "America/Los_Angeles",
];

export function SettingsForm({ settings, wardrobeAvailable }: { settings: FinanceSettingsView; wardrobeAvailable: boolean }) {
    const router = useRouter();
    const [isPending, startTransition] = useTransition();
    const [baseCurrency, setBaseCurrency] = useState<string>(settings.baseCurrency);
    const [timeZone, setTimeZone] = useState(settings.timeZone);
    const [monthlyGoal, setMonthlyGoal] = useState(minorToInput(settings.monthlyGoal));
    const [staleDays, setStaleDays] = useState(String(settings.staleDays));
    const [wardrobeSyncEnabled, setWardrobeSyncEnabled] = useState(settings.wardrobeSyncEnabled);
    const [fees, setFees] = useState(() =>
        Object.fromEntries(
            FINANCE_PLATFORMS.map((platform) => [
                platform,
                { percent: String(settings.feePresets[platform].percent), fixed: minorToInput(settings.feePresets[platform].fixed) },
            ]),
        ) as Record<string, { percent: string; fixed: string }>,
    );
    const zones = TIME_ZONES.includes(timeZone) ? TIME_ZONES : [timeZone, ...TIME_ZONES];

    const submit = (event: React.FormEvent) => {
        event.preventDefault();
        startTransition(async () => {
            const result = await saveFinanceSettings({
                baseCurrency,
                timeZone,
                monthlyGoal,
                staleDays: Number(staleDays),
                wardrobeSyncEnabled,
                feePresets: Object.fromEntries(
                    Object.entries(fees).map(([platform, fee]) => [platform, { percent: Number(fee.percent.replace(",", ".")) || 0, fixed: fee.fixed }]),
                ),
            });
            if (!result.ok) {
                toast.error(result.message);
                return;
            }
            toast.success(result.message ?? "Saved.");
            router.refresh();
        });
    };

    return (
        <form onSubmit={submit} className="grid max-w-3xl gap-5">
            <section className="bg-card surface grid gap-4 rounded-xl border p-4">
                <h2 className="font-semibold">Basics</h2>
                <div className="grid gap-3 sm:grid-cols-2">
                    <Field label="Main currency" hint="New purchases start in this currency, and Overview opens in it.">
                        <NativeSelect value={baseCurrency} onChange={(event) => setBaseCurrency(event.target.value)}>
                            {FINANCE_CURRENCIES.map((entry) => <option key={entry}>{entry}</option>)}
                        </NativeSelect>
                    </Field>
                    <Field label="Time zone" hint="Decides which day a late-night sale belongs to.">
                        <NativeSelect value={timeZone} onChange={(event) => setTimeZone(event.target.value)}>
                            {zones.map((entry) => <option key={entry}>{entry}</option>)}
                        </NativeSelect>
                    </Field>
                    <Field label="Monthly profit goal" hint="Leave empty for no goal.">
                        <MoneyInput currency={baseCurrency} value={monthlyGoal} onChange={(event) => setMonthlyGoal(event.target.value)} />
                    </Field>
                    <Field label="Slow mover after" htmlFor="finance-stale-days" hint="Days on hand before an item counts as a slow mover.">
                        <div className="relative">
                            <Input id="finance-stale-days" type="number" min={7} max={730} value={staleDays} onChange={(event) => setStaleDays(event.target.value)} className="pr-12" />
                            <span className="text-muted-foreground pointer-events-none absolute inset-y-0 right-3 flex items-center text-xs">days</span>
                        </div>
                    </Field>
                </div>
            </section>

            <section className="bg-card surface grid gap-4 rounded-xl border p-4">
                <div>
                    <h2 className="font-semibold">Selling fees</h2>
                    <p className="text-muted-foreground mt-1 text-sm">
                        Filled into the fee field when you record a sale. These are starting values only; fees depend on your country and seller account, so check them against a real payout.
                    </p>
                </div>
                <div className="grid gap-2">
                    {FINANCE_PLATFORMS.map((platform) => (
                        <div key={platform} className="grid grid-cols-[minmax(0,1fr)_7rem_8rem] items-center gap-3">
                            <span className="text-sm font-medium">{PLATFORM_LABELS[platform]}</span>
                            <div className="relative">
                                <Input
                                    inputMode="decimal"
                                    aria-label={`${PLATFORM_LABELS[platform]} fee percent`}
                                    value={fees[platform].percent}
                                    onChange={(event) => setFees((current) => ({ ...current, [platform]: { ...current[platform], percent: event.target.value } }))}
                                    className="pr-7 tabular-nums"
                                />
                                <span className="text-muted-foreground pointer-events-none absolute inset-y-0 right-3 flex items-center text-xs">%</span>
                            </div>
                            <MoneyInput
                                aria-label={`${PLATFORM_LABELS[platform]} fixed fee`}
                                currency={`+ ${baseCurrency}`}
                                value={fees[platform].fixed}
                                onChange={(event) => setFees((current) => ({ ...current, [platform]: { ...current[platform], fixed: event.target.value } }))}
                            />
                        </div>
                    ))}
                </div>
            </section>

            {wardrobeAvailable ? (
                <section className="bg-card surface flex items-start justify-between gap-4 rounded-xl border p-4">
                    <div>
                        <h2 className="font-semibold">Check my Vinted listings</h2>
                        <p className="text-muted-foreground mt-1 text-sm">
                            When you open Finance, Vintrack reads your own listings at most every 15 minutes and suggests sales and links. It only reads; nothing is changed on Vinted.
                        </p>
                    </div>
                    <Switch checked={wardrobeSyncEnabled} onCheckedChange={setWardrobeSyncEnabled} aria-label="Check my Vinted listings automatically" />
                </section>
            ) : null}

            <div>
                <Button type="submit" disabled={isPending}>
                    {isPending ? <Loader2 className="animate-spin" /> : null} Save settings
                </Button>
            </div>
        </form>
    );
}
