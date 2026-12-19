import { rejectForeignOrigin } from "@/lib/request-origin.server";
import { guardApiFeature } from "@/lib/features.server";
import { auth } from "@/auth";
import { NextRequest, NextResponse } from "next/server";
import { logAuditEvent } from "@/lib/audit";

const API_URL = process.env.VINTED_SERVICE_URL || "http://localhost:4000";

export async function POST(req: NextRequest) {
    const foreignOrigin = await rejectForeignOrigin();
    if (foreignOrigin) return foreignOrigin;
    const session = await auth();
    if (!session?.user?.id) {
        return NextResponse.json({ error: "Unauthorized" }, { status: 401 });
    }

    const featureDenied = await guardApiFeature(session.user.id, "offers");
    if (featureDenied) return featureDenied;

    try {
        const body = await req.text();
        const parsed = JSON.parse(body || "{}") as {
            item_id?: unknown;
            seller_id?: unknown;
            price?: unknown;
            currency?: unknown;
        };
        const res = await fetch(`${API_URL}/api/offers/send`, {
            method: "POST",
            headers: {
                "Content-Type": "application/json",
                "X-User-ID": session.user.id,
            },
            body,
        });

        let data;
        const text = await res.text();
        try {
            data = JSON.parse(text);
        } catch {
            data = { error: text || "An unknown error occurred" };
        }

        if (!res.ok) {
            await logAuditEvent({
                userId: session.user.id,
                action: "offer.send",
                targetType: "item",
                targetId:
                    typeof parsed.item_id === "number" ||
                    typeof parsed.item_id === "string"
                        ? parsed.item_id
                        : null,
                status: "failed",
                metadata: {
                    http_status: res.status,
                    seller_id: parsed.seller_id ?? null,
                    price: parsed.price ?? null,
                    currency: parsed.currency ?? null,
                },
            });
            return NextResponse.json(
                {
                    error:
                        data.error ||
                        data.message ||
                        `Request failed with status ${res.status}`,
                },
                { status: res.status },
            );
        }

        await logAuditEvent({
            userId: session.user.id,
            action: "offer.send",
            targetType: "item",
            targetId:
                typeof parsed.item_id === "number" ||
                typeof parsed.item_id === "string"
                    ? parsed.item_id
                    : null,
            status: "success",
            metadata: {
                http_status: res.status,
                seller_id: parsed.seller_id ?? null,
                price: parsed.price ?? null,
                currency: parsed.currency ?? null,
            },
        });
        return NextResponse.json(data, { status: res.status });
    } catch {
        await logAuditEvent({
            userId: session.user.id,
            action: "offer.send",
            targetType: "item",
            status: "failed",
            metadata: { error: "vinted_service_unreachable" },
        });
        return NextResponse.json(
            { error: "Vinted service unreachable" },
            { status: 502 },
        );
    }
}
