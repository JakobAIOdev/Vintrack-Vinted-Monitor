import { NextResponse } from "next/server";
import { auth } from "@/auth";
import { db } from "@/lib/db";
import { rejectForeignOrigin } from "@/lib/request-origin.server";
import {
    MAX_PUSH_DEVICES,
    parsePushSubscription,
    pushDeviceLabel,
} from "@/lib/push-subscription";
import { getVapidPublicKey } from "@/lib/web-push.server";

export const dynamic = "force-dynamic";

async function readJson(request: Request) {
    const length = Number(request.headers.get("content-length") ?? 0);
    if (length > 8 * 1024) return null;
    try {
        return (await request.json()) as unknown;
    } catch {
        return null;
    }
}

async function devicesFor(userId: string) {
    return db.push_subscriptions.findMany({
        where: { userId },
        orderBy: { updated_at: "desc" },
        select: { endpoint: true, device_label: true, created_at: true },
    });
}

function deviceList(devices: Awaited<ReturnType<typeof devicesFor>>) {
    return devices.map((device) => ({
        endpoint: device.endpoint,
        label: device.device_label ?? "Browser",
        createdAt: device.created_at.toISOString(),
    }));
}

export async function GET() {
    const session = await auth();
    if (!session?.user?.id) {
        return NextResponse.json({ error: "Unauthorized" }, { status: 401 });
    }
    const publicKey = getVapidPublicKey();
    return NextResponse.json({
        configured: publicKey !== null,
        publicKey,
        devices: deviceList(await devicesFor(session.user.id)),
    });
}

export async function POST(request: Request) {
    const foreignOrigin = await rejectForeignOrigin();
    if (foreignOrigin) return foreignOrigin;
    const session = await auth();
    if (!session?.user?.id) {
        return NextResponse.json({ error: "Unauthorized" }, { status: 401 });
    }
    if (!getVapidPublicKey()) {
        return NextResponse.json(
            { error: "Push notifications are not set up on this instance" },
            { status: 503 },
        );
    }
    const body = (await readJson(request)) as { subscription?: unknown } | null;
    const subscription = parsePushSubscription(body?.subscription);
    if (!subscription) {
        return NextResponse.json(
            { error: "Invalid push subscription" },
            { status: 400 },
        );
    }

    const userId = session.user.id;
    const label = pushDeviceLabel(request.headers.get("user-agent"));
    await db.$transaction(async (tx) => {
        // The same browser may switch accounts; the endpoint then follows the
        // member who signed in last.
        await tx.push_subscriptions.upsert({
            where: { endpoint: subscription.endpoint },
            create: { userId, ...subscription, device_label: label },
            update: { userId, ...subscription, device_label: label },
        });
        const stale = await tx.push_subscriptions.findMany({
            where: { userId },
            orderBy: [{ updated_at: "desc" }, { id: "desc" }],
            skip: MAX_PUSH_DEVICES,
            select: { id: true },
        });
        if (stale.length > 0) {
            await tx.push_subscriptions.deleteMany({
                where: { id: { in: stale.map((device) => device.id) } },
            });
        }
    });

    return NextResponse.json({
        success: true,
        devices: deviceList(await devicesFor(userId)),
    });
}

export async function DELETE(request: Request) {
    const foreignOrigin = await rejectForeignOrigin();
    if (foreignOrigin) return foreignOrigin;
    const session = await auth();
    if (!session?.user?.id) {
        return NextResponse.json({ error: "Unauthorized" }, { status: 401 });
    }
    const body = (await readJson(request)) as { endpoint?: unknown } | null;
    if (typeof body?.endpoint !== "string" || body.endpoint.length > 2048) {
        return NextResponse.json(
            { error: "Invalid endpoint" },
            { status: 400 },
        );
    }
    await db.push_subscriptions.deleteMany({
        where: { userId: session.user.id, endpoint: body.endpoint },
    });
    return NextResponse.json({
        success: true,
        devices: deviceList(await devicesFor(session.user.id)),
    });
}
