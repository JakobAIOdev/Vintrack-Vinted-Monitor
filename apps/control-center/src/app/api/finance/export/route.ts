import { NextRequest, NextResponse } from "next/server";
import { auth } from "@/auth";
import { guardApiFeature } from "@/lib/features.server";
import { csvAmount, toCsv } from "@/lib/finance/csv";
import { getFinanceSettings } from "@/lib/finance/finance.server";
import { saleGrossProfit } from "@/lib/finance/metrics";
import {
    loadExpenses,
    loadItems,
    loadPurchases,
    loadSales,
} from "@/lib/finance/queries.server";

const TYPES = ["items", "sales", "purchases", "expenses"] as const;
type ExportType = (typeof TYPES)[number];

export async function GET(req: NextRequest) {
    const session = await auth();
    const userId = session?.user?.id;
    if (!userId) return NextResponse.json({ error: "Unauthorized" }, { status: 401 });
    const denied = await guardApiFeature(userId, "finance");
    if (denied) return denied;

    const type = req.nextUrl.searchParams.get("type") as ExportType;
    if (!TYPES.includes(type)) return NextResponse.json({ error: "Unknown export" }, { status: 400 });
    const yearParam = req.nextUrl.searchParams.get("year") ?? "";
    const year = /^\d{4}$/.test(yearParam) ? yearParam : null;
    const inYear = (key: string) => !year || key.startsWith(`${year}-`);
    const settings = await getFinanceSettings(userId);
    const tz = settings.timeZone;

    let csv: string;
    if (type === "items") {
        const items = await loadItems(userId, tz);
        csv = toCsv(items.filter((item) => inYear(item.acquiredKey)), [
            { header: "SKU", value: (item) => item.sku },
            { header: "Title", value: (item) => item.title },
            { header: "Brand", value: (item) => item.brand },
            { header: "Size", value: (item) => item.size },
            { header: "Category", value: (item) => item.category },
            { header: "Condition", value: (item) => item.condition },
            { header: "Status", value: (item) => item.status },
            { header: "Purchase date", value: (item) => item.acquiredKey },
            { header: "Bought on", value: (item) => item.purchasePlatform },
            { header: "Cost", value: (item) => csvAmount(item.cost) },
            { header: "Expected price", value: (item) => csvAmount(item.estimatedValue) },
            { header: "Item expenses", value: (item) => csvAmount(item.itemExpenses) },
            { header: "Sale date", value: (item) => item.sale?.soldKey },
            { header: "Sold on", value: (item) => item.sale?.platform },
            { header: "Revenue", value: (item) => csvAmount(item.sale?.revenue) },
            { header: "Profit", value: (item) => csvAmount(item.sale?.profit) },
            { header: "Currency", value: (item) => item.currency },
            { header: "Storage", value: (item) => item.storageLocation },
            { header: "Tags", value: (item) => item.tags.join(", ") },
            { header: "Vinted listing ID", value: (item) => item.vintedListingId },
            { header: "Notes", value: (item) => item.notes },
        ]);
    } else if (type === "sales") {
        const sales = await loadSales(userId, tz);
        const lines = sales
            .filter((sale) => inYear(sale.soldKey))
            .flatMap((sale) => sale.lines.map((line) => ({ sale, line })));
        csv = toCsv(lines, [
            { header: "Sale date", value: ({ sale }) => sale.soldKey },
            { header: "Sale ID", value: ({ sale }) => sale.groupId },
            { header: "Status", value: ({ sale }) => sale.status },
            { header: "Platform", value: ({ sale }) => sale.platform },
            { header: "Buyer", value: ({ sale }) => sale.buyer },
            { header: "SKU", value: ({ line }) => line.sku },
            { header: "Title", value: ({ line }) => line.title },
            { header: "Brand", value: ({ line }) => line.brand },
            { header: "Purchase date", value: ({ line }) => line.acquiredKey },
            { header: "Sale price", value: ({ line }) => csvAmount(line.salePrice) },
            { header: "Shipping charged", value: ({ line }) => csvAmount(line.shippingCharged) },
            { header: "Platform fee", value: ({ line }) => csvAmount(line.platformFee) },
            { header: "Shipping cost", value: ({ line }) => csvAmount(line.shippingCost) },
            { header: "Other costs", value: ({ line }) => csvAmount(line.otherCost) },
            { header: "Item cost", value: ({ line }) => csvAmount(line.itemCost) },
            { header: "Profit", value: ({ line }) => csvAmount(saleGrossProfit(line)) },
            { header: "Currency", value: ({ sale }) => sale.currency },
            { header: "Paid out", value: ({ sale }) => sale.paidOutKey },
        ]);
    } else if (type === "purchases") {
        const purchases = await loadPurchases(userId, tz);
        csv = toCsv(purchases.filter((purchase) => inYear(purchase.purchasedKey)), [
            { header: "Purchase date", value: (purchase) => purchase.purchasedKey },
            { header: "Platform", value: (purchase) => purchase.platform },
            { header: "Seller", value: (purchase) => purchase.seller },
            { header: "Items", value: (purchase) => purchase.items.map((item) => `${item.sku} ${item.title}`).join("; ") },
            { header: "Price paid", value: (purchase) => csvAmount(purchase.itemCost) },
            { header: "Buyer protection", value: (purchase) => csvAmount(purchase.buyerFee) },
            { header: "Shipping", value: (purchase) => csvAmount(purchase.shippingCost) },
            { header: "Other", value: (purchase) => csvAmount(purchase.otherCost) },
            { header: "Total", value: (purchase) => csvAmount(purchase.total) },
            { header: "Currency", value: (purchase) => purchase.currency },
            { header: "Link", value: (purchase) => purchase.sourceUrl },
            { header: "Notes", value: (purchase) => purchase.notes },
        ]);
    } else {
        const expenses = await loadExpenses(userId, tz);
        csv = toCsv(expenses.filter((expense) => inYear(expense.spentKey)), [
            { header: "Date", value: (expense) => expense.spentKey },
            { header: "Category", value: (expense) => expense.category },
            { header: "Amount", value: (expense) => csvAmount(expense.amount) },
            { header: "Currency", value: (expense) => expense.currency },
            { header: "Item", value: (expense) => expense.itemTitle },
            { header: "Note", value: (expense) => expense.note },
        ]);
    }

    const filename = `vintrack-${type}${year ? `-${year}` : ""}.csv`;
    // The byte order mark makes Excel read UTF-8 umlauts correctly.
    return new NextResponse(`﻿${csv}`, {
        headers: {
            "Content-Type": "text/csv; charset=utf-8",
            "Content-Disposition": `attachment; filename="${filename}"`,
            "Cache-Control": "no-store",
        },
    });
}
