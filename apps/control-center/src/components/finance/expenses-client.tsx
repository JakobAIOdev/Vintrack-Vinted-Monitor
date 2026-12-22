"use client";

import { useMemo, useState, useTransition } from "react";
import { useRouter } from "next/navigation";
import { Loader2, Pencil, Plus, Trash2, Wallet } from "lucide-react";
import { toast } from "sonner";
import { deleteExpense, saveExpense } from "@/actions/finance";
import { Button } from "@/components/ui/button";
import {
    Dialog,
    DialogContent,
    DialogDescription,
    DialogFooter,
    DialogHeader,
    DialogTitle,
} from "@/components/ui/dialog";
import { Input } from "@/components/ui/input";
import {
    EXPENSE_CATEGORIES,
    EXPENSE_CATEGORY_LABELS,
    FINANCE_CURRENCIES,
    type ExpenseCategory,
} from "@/lib/finance/constants";
import { formatMoney, minorToInput } from "@/lib/finance/money";
import type { ExpenseView } from "@/lib/finance/queries.server";
import { Field, MoneyInput, NativeSelect } from "./fields";

type Editing = { id: string | null; spentAt: string; category: string; amount: string; currency: string; itemId: string; note: string };

export function ExpensesClient({
    expenses,
    items,
    baseCurrency,
    todayKey,
}: {
    expenses: ExpenseView[];
    items: Array<{ id: string; label: string }>;
    baseCurrency: string;
    todayKey: string;
}) {
    const router = useRouter();
    const [isPending, startTransition] = useTransition();
    const [editing, setEditing] = useState<Editing | null>(null);
    const [category, setCategory] = useState("");

    const totals = useMemo(() => {
        const map = new Map<string, Map<string, number>>();
        for (const expense of expenses) {
            if (!expense.spentKey.startsWith(todayKey.slice(0, 7))) continue;
            const byCategory = map.get(expense.currency) ?? new Map<string, number>();
            byCategory.set(expense.category, (byCategory.get(expense.category) ?? 0) + expense.amount);
            map.set(expense.currency, byCategory);
        }
        return map;
    }, [expenses, todayKey]);

    const filtered = category ? expenses.filter((expense) => expense.category === category) : expenses;

    const startNew = () =>
        setEditing({ id: null, spentAt: todayKey, category: "packaging", amount: "", currency: baseCurrency, itemId: "", note: "" });

    const save = (event: React.FormEvent) => {
        event.preventDefault();
        if (!editing) return;
        startTransition(async () => {
            const result = await saveExpense(editing.id, { ...editing, itemId: editing.itemId || null });
            if (!result.ok) {
                toast.error(result.message);
                return;
            }
            toast.success(result.message ?? "Saved.");
            setEditing(null);
            router.refresh();
        });
    };

    const remove = (id: string) =>
        startTransition(async () => {
            const result = await deleteExpense(id);
            if (!result.ok) toast.error(result.message);
            else {
                toast.success(result.message ?? "Deleted.");
                router.refresh();
            }
        });

    return (
        <div className="space-y-4">
            <div className="flex flex-wrap items-center justify-between gap-3">
                <div className="flex flex-wrap items-center gap-2">
                    <NativeSelect aria-label="Category" value={category} onChange={(event) => setCategory(event.target.value)} className="w-auto">
                        <option value="">All categories</option>
                        {EXPENSE_CATEGORIES.map((entry) => <option key={entry} value={entry}>{EXPENSE_CATEGORY_LABELS[entry]}</option>)}
                    </NativeSelect>
                </div>
                <Button size="sm" onClick={startNew}><Plus /> Add expense</Button>
            </div>

            {[...totals.entries()].map(([currency, byCategory]) => (
                <div key={currency} className="bg-card surface flex flex-wrap gap-x-8 gap-y-3 rounded-xl border p-4">
                    <div>
                        <p className="text-muted-foreground text-xs">This month</p>
                        <p className="text-lg font-semibold tabular-nums">
                            {formatMoney([...byCategory.values()].reduce((sum, value) => sum + value, 0), currency)}
                        </p>
                    </div>
                    {[...byCategory.entries()].sort((a, b) => b[1] - a[1]).map(([key, amount]) => (
                        <div key={key}>
                            <p className="text-muted-foreground text-xs">{EXPENSE_CATEGORY_LABELS[key as ExpenseCategory] ?? key}</p>
                            <p className="text-sm font-medium tabular-nums">{formatMoney(amount, currency)}</p>
                        </div>
                    ))}
                </div>
            ))}

            {expenses.length === 0 ? (
                <div className="bg-card/80 flex flex-col items-center rounded-xl border border-dashed py-12 text-center">
                    <Wallet className="text-muted-foreground/45 mb-3 size-9" aria-hidden="true" />
                    <p className="font-medium">No expenses yet</p>
                    <p className="text-muted-foreground mt-1 max-w-md text-sm">
                        Packaging, tape, bumps and trips to the post office add up. Record them here so your net profit is honest.
                    </p>
                </div>
            ) : (
                <ul className="bg-card surface divide-y rounded-xl border">
                    {filtered.map((expense) => (
                        <li key={expense.id} className="flex items-center gap-3 px-4 py-3">
                            <div className="min-w-0 flex-1">
                                <p className="truncate text-sm font-medium">
                                    {EXPENSE_CATEGORY_LABELS[expense.category as ExpenseCategory] ?? expense.category}
                                    {expense.note ? <span className="text-muted-foreground font-normal"> · {expense.note}</span> : null}
                                </p>
                                <p className="text-muted-foreground truncate text-xs">
                                    {expense.spentKey}
                                    {expense.itemTitle ? ` · for ${expense.itemTitle}` : ""}
                                </p>
                            </div>
                            <p className="text-sm font-semibold tabular-nums">{formatMoney(expense.amount, expense.currency)}</p>
                            <Button
                                size="icon-sm"
                                variant="ghost"
                                aria-label="Edit expense"
                                onClick={() =>
                                    setEditing({
                                        id: expense.id,
                                        spentAt: expense.spentKey,
                                        category: expense.category,
                                        amount: minorToInput(expense.amount),
                                        currency: expense.currency,
                                        itemId: expense.itemId ?? "",
                                        note: expense.note ?? "",
                                    })
                                }
                            >
                                <Pencil />
                            </Button>
                            <Button size="icon-sm" variant="ghost" className="text-destructive" aria-label="Delete expense" disabled={isPending} onClick={() => remove(expense.id)}>
                                <Trash2 />
                            </Button>
                        </li>
                    ))}
                </ul>
            )}

            <Dialog open={editing !== null} onOpenChange={(open) => !open && setEditing(null)}>
                <DialogContent className="sm:max-w-md">
                    {editing ? (
                        <form onSubmit={save} className="grid gap-4">
                            <DialogHeader>
                                <DialogTitle>{editing.id ? "Edit expense" : "Add expense"}</DialogTitle>
                                <DialogDescription>Expenses count against net profit on the day they were paid.</DialogDescription>
                            </DialogHeader>
                            <div className="grid grid-cols-2 gap-3">
                                <Field label="Category">
                                    <NativeSelect value={editing.category} onChange={(event) => setEditing({ ...editing, category: event.target.value })}>
                                        {EXPENSE_CATEGORIES.map((entry) => <option key={entry} value={entry}>{EXPENSE_CATEGORY_LABELS[entry]}</option>)}
                                    </NativeSelect>
                                </Field>
                                <Field label="Date">
                                    <Input type="date" value={editing.spentAt} max={todayKey} onChange={(event) => setEditing({ ...editing, spentAt: event.target.value })} required />
                                </Field>
                                <Field label="Amount">
                                    <MoneyInput currency={editing.currency} value={editing.amount} onChange={(event) => setEditing({ ...editing, amount: event.target.value })} required autoFocus />
                                </Field>
                                <Field label="Currency">
                                    <NativeSelect value={editing.currency} onChange={(event) => setEditing({ ...editing, currency: event.target.value })}>
                                        {FINANCE_CURRENCIES.map((entry) => <option key={entry}>{entry}</option>)}
                                    </NativeSelect>
                                </Field>
                            </div>
                            <Field label="For an item (optional)" hint="Item expenses also lower that flip's profit.">
                                <NativeSelect value={editing.itemId} onChange={(event) => setEditing({ ...editing, itemId: event.target.value })}>
                                    <option value="">No item, general expense</option>
                                    {items.map((item) => <option key={item.id} value={item.id}>{item.label}</option>)}
                                </NativeSelect>
                            </Field>
                            <Field label="Note">
                                <Input value={editing.note} onChange={(event) => setEditing({ ...editing, note: event.target.value })} maxLength={500} />
                            </Field>
                            <DialogFooter>
                                <Button type="button" variant="outline" onClick={() => setEditing(null)}>Cancel</Button>
                                <Button type="submit" disabled={isPending}>{isPending ? <Loader2 className="animate-spin" /> : null} Save</Button>
                            </DialogFooter>
                        </form>
                    ) : null}
                </DialogContent>
            </Dialog>
        </div>
    );
}
