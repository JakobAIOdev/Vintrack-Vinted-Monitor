import "server-only";

import { isValidVapidPublicKey } from "@/lib/push-subscription";

// The control center only needs the public key: browsers subscribe with it,
// and the worker signs every push with the matching private key.
export function getVapidPublicKey() {
    const key = process.env.VAPID_PUBLIC_KEY?.trim();
    return key && isValidVapidPublicKey(key) ? key.replace(/=+$/, "") : null;
}
