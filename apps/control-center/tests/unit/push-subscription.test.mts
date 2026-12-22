import test from "node:test";
import assert from "node:assert/strict";
import {
    isAllowedPushEndpoint,
    isValidVapidPublicKey,
    parsePushSubscription,
    pushDeviceLabel,
} from "../../src/lib/push-subscription.ts";

// Synthetic keys from RFC 8291, Appendix A.
const p256dh =
    "BCVxsr7N_eNgVRqvHtD0zTZsEc6-VV-JvLexhqUzORcxaOzi6-AYWXvTBHm4bjyPjs7Vd8pZGH6SRpkNtoIAiw4";
const auth = "BTBZMqHH6r4Tts7J_aSIgg";

test("allows only the push services browsers use", () => {
    for (const endpoint of [
        "https://fcm.googleapis.com/fcm/send/abc",
        "https://web.push.apple.com/QGuQyavXutnMH",
        "https://updates.push.services.mozilla.com/wpush/v2/abc",
        "https://db5p.notify.windows.com/w/?token=abc",
    ]) {
        assert.equal(isAllowedPushEndpoint(endpoint), true, endpoint);
    }
    for (const endpoint of [
        "http://fcm.googleapis.com/fcm/send/abc",
        "https://fcm.googleapis.com:8443/fcm/send/abc",
        "https://user:pass@fcm.googleapis.com/fcm/send/abc",
        "https://fcm.googleapis.com.evil.example/x",
        "https://evil.example/web.push.apple.com",
        "https://127.0.0.1/x",
        "https://localhost/x",
        "https://postgres:5432/x",
        "not a url",
    ]) {
        assert.equal(isAllowedPushEndpoint(endpoint), false, endpoint);
    }
});

test("parses a serialized PushSubscription", () => {
    const parsed = parsePushSubscription({
        endpoint: "https://fcm.googleapis.com/fcm/send/abc",
        expirationTime: null,
        keys: { p256dh, auth },
    });
    assert.deepEqual(parsed, {
        endpoint: "https://fcm.googleapis.com/fcm/send/abc",
        p256dh,
        auth,
    });
});

test("rejects subscriptions with unusable keys or endpoints", () => {
    const base = {
        endpoint: "https://fcm.googleapis.com/fcm/send/abc",
        keys: { p256dh, auth },
    };
    assert.equal(parsePushSubscription(null), null);
    assert.equal(parsePushSubscription("string"), null);
    assert.equal(
        parsePushSubscription({
            ...base,
            endpoint: "https://internal.example/x",
        }),
        null,
    );
    assert.equal(
        parsePushSubscription({
            ...base,
            endpoint: `https://fcm.googleapis.com/${"a".repeat(2100)}`,
        }),
        null,
    );
    assert.equal(parsePushSubscription({ ...base, keys: undefined }), null);
    assert.equal(
        parsePushSubscription({ ...base, keys: { p256dh: "AAAA", auth } }),
        null,
    );
    assert.equal(
        parsePushSubscription({ ...base, keys: { p256dh, auth: "c2hvcnQ" } }),
        null,
    );
    assert.equal(
        parsePushSubscription({
            ...base,
            keys: { p256dh: `${p256dh}!`, auth },
        }),
        null,
    );
    // A compressed point (0x02/0x03 prefix) is not what browsers send.
    const compressed = Buffer.from(p256dh, "base64url");
    compressed[0] = 0x02;
    assert.equal(
        parsePushSubscription({
            ...base,
            keys: { p256dh: compressed.toString("base64url"), auth },
        }),
        null,
    );
});

test("validates the VAPID public key shape", () => {
    assert.equal(isValidVapidPublicKey(p256dh), true);
    assert.equal(isValidVapidPublicKey(`${p256dh}=`), true);
    assert.equal(isValidVapidPublicKey(""), false);
    assert.equal(isValidVapidPublicKey(undefined), false);
    assert.equal(isValidVapidPublicKey("BCVxsr7N"), false);
});

test("labels devices from the user agent", () => {
    assert.equal(
        pushDeviceLabel(
            "Mozilla/5.0 (iPhone; CPU iPhone OS 18_2 like Mac OS X) AppleWebKit/605.1.15",
        ),
        "iPhone",
    );
    assert.equal(
        pushDeviceLabel("Mozilla/5.0 (Linux; Android 15; Pixel 9) Chrome/131"),
        "Android",
    );
    assert.equal(
        pushDeviceLabel("Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7)"),
        "Mac",
    );
    assert.equal(pushDeviceLabel(null), "Browser");
});
