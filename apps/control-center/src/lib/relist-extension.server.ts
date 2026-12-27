import "server-only";

import {
    authenticateExtensionRequest,
    extensionJson,
} from "@/lib/extension-auth.server";
import { getFeatureAccessForUser } from "@/lib/features.server";
import { requestRelist, type RelistRequest } from "@/lib/relist.server";

// Forwards a relist request of the member this browser is linked to. The
// extension starts relists from Vinted pages with its link token; the same
// feature policy and vinted-service checks apply as on Your Listings.
export async function forwardExtensionRelist(
    request: Request,
    path: string,
    init: RelistRequest,
) {
    const authentication = await authenticateExtensionRequest(request);
    if (!authentication.ok) return authentication.response;
    const { userId } = authentication.principal;

    const access = await getFeatureAccessForUser("relist_listings", userId);
    if (!access.allowed) {
        return extensionJson(
            {
                code: "FEATURE_UNAVAILABLE",
                feature: access.feature,
                reason: access.reason,
                error: "Relist Listings is not available for your account.",
            },
            403,
        );
    }

    const { status, data } = await requestRelist(userId, path, init);
    return extensionJson(data, status);
}
