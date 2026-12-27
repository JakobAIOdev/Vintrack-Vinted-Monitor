import { extensionJson, extensionOptions } from "@/lib/extension-auth.server";
import { forwardExtensionRelist } from "@/lib/relist-extension.server";
import { isRelistId } from "@/lib/relist.server";

export const dynamic = "force-dynamic";

export function OPTIONS() {
    return extensionOptions();
}

// Leases the relist and returns the next step for the member's browser.
export async function POST(
    request: Request,
    { params }: { params: Promise<{ id: string }> },
) {
    const { id } = await params;
    // The id becomes a path segment of an internal request.
    if (!isRelistId(id))
        return extensionJson({ error: "Invalid relist id" }, 400);
    return forwardExtensionRelist(
        request,
        `/api/items/relist/${id}/browser/claim`,
        { method: "POST" },
    );
}
