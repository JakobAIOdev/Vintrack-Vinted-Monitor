"use client";

import { useMemo, useRef, useState, useTransition } from "react";
import { useRouter } from "next/navigation";
import { FileUp, Loader2 } from "lucide-react";
import { toast } from "sonner";
import { importCsv } from "@/actions/finance";
import { Button } from "@/components/ui/button";
import {
    FINANCE_CURRENCIES,
    FINANCE_PLATFORMS,
    PLATFORM_LABELS,
    type FinanceCurrency,
} from "@/lib/finance/constants";
import {
    IMPORT_FIELDS,
    IMPORT_FIELD_LABELS,
    MAX_IMPORT_BYTES,
    buildImportRows,
    guessMapping,
    parseCsv,
    type ImportMapping,
} from "@/lib/finance/csv";
import { formatMoney } from "@/lib/finance/money";
import { Field, NativeSelect } from "./fields";

export function ImportCard({ baseCurrency, todayKey }: { baseCurrency: string; todayKey: string }) {
    const router = useRouter();
    const fileInput = useRef<HTMLInputElement>(null);
    const [isPending, startTransition] = useTransition();
    const [file, setFile] = useState<{ name: string; text: string } | null>(null);
    const [mapping, setMapping] = useState<ImportMapping>({});
    const [currency, setCurrency] = useState(baseCurrency);
    const [platform, setPlatform] = useState("vinted");

    const parsed = useMemo(() => (file ? parseCsv(file.text) : null), [file]);
    const headers = parsed?.rows[0] ?? [];
    const preview = useMemo(() => {
        if (!parsed) return null;
        return buildImportRows(parsed.rows.slice(1), mapping, {
            currency: currency as FinanceCurrency,
            platform: platform as (typeof FINANCE_PLATFORMS)[number],
            todayKey,
        });
    }, [parsed, mapping, currency, platform, todayKey]);

    const readFile = async (selected: File | undefined) => {
        if (!selected) return;
        if (selected.size > MAX_IMPORT_BYTES) {
            toast.error("The file is larger than 900 KB. Split it into smaller files.");
            return;
        }
        const text = await selected.text();
        const rows = parseCsv(text).rows;
        if (rows.length < 2) {
            toast.error("The file needs a header row and at least one item.");
            return;
        }
        setFile({ name: selected.name, text });
        setMapping(guessMapping(rows[0]));
    };

    const submit = () => {
        if (!file) return;
        startTransition(async () => {
            const result = await importCsv({ text: file.text, mapping, currency, platform });
            if (!result.ok) {
                toast.error(result.message);
                return;
            }
            toast.success(result.message ?? "Imported.");
            setFile(null);
            if (fileInput.current) fileInput.current.value = "";
            router.refresh();
        });
    };

    return (
        <section id="import" className="bg-card surface scroll-mt-6 rounded-xl border p-4" aria-labelledby="import-title">
            <h2 id="import-title" className="font-semibold">Import from a spreadsheet</h2>
            <p className="text-muted-foreground mt-1 text-sm">
                One row per item: title, purchase price and date, and if it sold, the sale price and date. Save your sheet as CSV first. Column names in German or English are recognised.
            </p>
            <div className="mt-3 flex flex-wrap items-center gap-2">
                <input
                    ref={fileInput}
                    type="file"
                    accept=".csv,text/csv,text/plain"
                    className="sr-only"
                    id="finance-import-file"
                    onChange={(event) => void readFile(event.target.files?.[0])}
                />
                <Button variant="outline" size="sm" asChild>
                    <label htmlFor="finance-import-file" className="cursor-pointer">
                        <FileUp /> {file ? "Choose another file" : "Choose CSV file"}
                    </label>
                </Button>
                {file ? <span className="text-muted-foreground text-sm">{file.name} · {Math.max(0, (parsed?.rows.length ?? 1) - 1)} rows</span> : null}
            </div>

            {file && preview ? (
                <div className="mt-4 grid gap-4">
                    <div className="grid grid-cols-2 gap-3 sm:grid-cols-3 lg:grid-cols-6">
                        {IMPORT_FIELDS.map((field) => (
                            <Field key={field} label={IMPORT_FIELD_LABELS[field]}>
                                <NativeSelect
                                    value={mapping[field] ?? ""}
                                    onChange={(event) =>
                                        setMapping((current) => {
                                            const next = { ...current };
                                            if (event.target.value === "") delete next[field];
                                            else next[field] = Number(event.target.value);
                                            return next;
                                        })
                                    }
                                >
                                    <option value="">Not in file</option>
                                    {headers.map((header, index) => (
                                        <option key={index} value={index}>{header || `Column ${index + 1}`}</option>
                                    ))}
                                </NativeSelect>
                            </Field>
                        ))}
                        <Field label="Default currency">
                            <NativeSelect value={currency} onChange={(event) => setCurrency(event.target.value)}>
                                {FINANCE_CURRENCIES.map((entry) => <option key={entry}>{entry}</option>)}
                            </NativeSelect>
                        </Field>
                        <Field label="Default platform">
                            <NativeSelect value={platform} onChange={(event) => setPlatform(event.target.value)}>
                                {FINANCE_PLATFORMS.map((entry) => <option key={entry} value={entry}>{PLATFORM_LABELS[entry]}</option>)}
                            </NativeSelect>
                        </Field>
                    </div>

                    <div className="overflow-x-auto rounded-lg border">
                        <table className="w-full min-w-[560px] text-xs tabular-nums">
                            <thead className="bg-muted/50 text-muted-foreground text-left">
                                <tr>
                                    <th className="px-3 py-2 font-medium">Title</th>
                                    <th className="px-3 py-2 font-medium">Bought</th>
                                    <th className="px-3 py-2 text-right font-medium">Cost</th>
                                    <th className="px-3 py-2 font-medium">Sold</th>
                                    <th className="px-3 py-2 text-right font-medium">Sale price</th>
                                </tr>
                            </thead>
                            <tbody className="divide-y">
                                {preview.rows.slice(0, 5).map((row) => (
                                    <tr key={row.line}>
                                        <td className="max-w-[16rem] truncate px-3 py-1.5">{row.title}</td>
                                        <td className="px-3 py-1.5">{row.purchaseKey}</td>
                                        <td className="px-3 py-1.5 text-right">{formatMoney(row.purchasePrice, row.currency)}</td>
                                        <td className="px-3 py-1.5">{row.sale?.key ?? "—"}</td>
                                        <td className="px-3 py-1.5 text-right">{row.sale ? formatMoney(row.sale.price, row.currency) : "—"}</td>
                                    </tr>
                                ))}
                            </tbody>
                        </table>
                    </div>
                    {preview.errors.length ? (
                        <ul className="text-xs text-amber-800 dark:text-amber-400">
                            {preview.errors.slice(0, 5).map((error) => (
                                <li key={`${error.line}-${error.message}`}>Row {error.line}: {error.message}</li>
                            ))}
                            {preview.errors.length > 5 ? <li>… and {preview.errors.length - 5} more rows that will be skipped.</li> : null}
                        </ul>
                    ) : null}
                    <div className="flex flex-wrap items-center gap-3">
                        <Button onClick={submit} disabled={isPending || preview.rows.length === 0}>
                            {isPending ? <Loader2 className="animate-spin" /> : null}
                            Import {preview.rows.length} item{preview.rows.length === 1 ? "" : "s"}
                        </Button>
                        <Button variant="ghost" onClick={() => setFile(null)}>Cancel</Button>
                    </div>
                </div>
            ) : null}
        </section>
    );
}
