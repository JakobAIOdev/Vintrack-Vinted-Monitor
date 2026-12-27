import { extensionJson, extensionOptions } from "@/lib/extension-auth.server";
import { forwardExtensionRelist } from "@/lib/relist-extension.server";
import { parseRelistStart } from "@/lib/relist.server";

export const dynamic = "force-dynamic";

export function OPTIONS() {
    return extensionOptions();
}

export async function GET(request: Request) {
    return forwardExtensionRelist(request, "/api/items/relist", {
        method: "GET",
    });
}

// Saves the listing and its photos. Nothing is deleted yet: the extension
// then claims and runs each step in the member's Vinted tab.
export async function POST(request: Request) {
    const start = parseRelistStart(await request.json().catch(() => null));
    if ("error" in start) return extensionJson({ error: start.error }, 400);
    return forwardExtensionRelist(request, "/api/items/relist", {
        method: "POST",
        body: { ...start, executor: "browser" },
    });
}
