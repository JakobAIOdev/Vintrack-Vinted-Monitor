import "server-only";

// Reads a request body as text and stops as soon as it exceeds maxBytes, so an
// anonymous client cannot make the server buffer an arbitrarily large upload.
// Returns null when the body is too large.
export async function readBoundedText(request: Request, maxBytes: number) {
    const reader = request.body?.getReader();
    if (!reader) return "";
    const chunks: Uint8Array[] = [];
    let size = 0;
    while (true) {
        const part = await reader.read();
        if (part.done) break;
        size += part.value.byteLength;
        if (size > maxBytes) {
            await reader.cancel();
            return null;
        }
        chunks.push(part.value);
    }
    const bytes = new Uint8Array(size);
    let offset = 0;
    for (const chunk of chunks) {
        bytes.set(chunk, offset);
        offset += chunk.byteLength;
    }
    return new TextDecoder().decode(bytes);
}
