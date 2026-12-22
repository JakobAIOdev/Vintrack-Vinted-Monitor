import { NextResponse } from "next/server";
import { auth } from "@/auth";
import { db } from "@/lib/db";
import { destinationFingerprint } from "@/lib/alert-outbox";
import { rejectForeignOrigin } from "@/lib/request-origin.server";
import { getVapidPublicKey } from "@/lib/web-push.server";

export const dynamic = "force-dynamic";

const TEST_COOLDOWN_MS = 15_000;

// Queues a test through the worker's delivery pipeline, so a successful test
// also proves the worker's VAPID key matches the one browsers subscribed with.
export async function POST() {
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
    const userId = session.user.id;
    const devices = await db.push_subscriptions.count({ where: { userId } });
    if (devices === 0) {
        return NextResponse.json(
            { error: "Turn on push notifications on this device first" },
            { status: 400 },
        );
    }
    const recent = await db.alert_notifications.findFirst({
        where: {
            user_id: userId,
            kind: "push_test",
            created_at: { gt: new Date(Date.now() - TEST_COOLDOWN_MS) },
        },
        select: { id: true },
    });
    if (recent) {
        return NextResponse.json(
            { error: "A test was just sent. Try again in a few seconds." },
            { status: 429 },
        );
    }

    const now = Date.now();
    await db.alert_notifications.create({
        data: {
            user_id: userId,
            kind: "push_test",
            payload_version: 1,
            payload: {
                version: 1,
                kind: "push_test",
                title: "Push notifications work",
                message: "New matching listings will appear here.",
            },
            idempotency_key: `push_test:${userId}:${now}`,
            expires_at: new Date(now + 2 * 60 * 1000),
            deliveries: {
                create: {
                    channel: "push",
                    destination_fingerprint: destinationFingerprint(
                        "push",
                        userId,
                    ),
                },
            },
            events: {
                create: {
                    userId,
                    channel: "push",
                    status: "queued",
                    notification_kind: "push_test",
                },
            },
        },
    });

    return NextResponse.json({ success: true, devices });
}
