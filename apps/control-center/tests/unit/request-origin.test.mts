import test from "node:test";
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import vm from "node:vm";
import ts from "typescript";

function load(requestHeaders: Record<string, string>, authUrl?: string) {
    const exports = {} as {
        isForeignOrigin: (headers: Headers) => boolean;
        rejectForeignOrigin: () => Promise<Response | null>;
    };
    const modules: Record<string, unknown> = {
        "server-only": {},
        "next/headers": { headers: async () => new Headers(requestHeaders) },
        "next/server": { NextResponse: { json: Response.json } },
    };
    const source = ts.transpileModule(
        readFileSync(
            new URL("../../src/lib/request-origin.server.ts", import.meta.url),
            "utf8",
        ),
        {
            compilerOptions: {
                module: ts.ModuleKind.CommonJS,
                target: ts.ScriptTarget.ES2022,
            },
        },
    ).outputText;
    vm.runInNewContext(source, {
        exports,
        URL,
        Set,
        process: { env: authUrl ? { AUTH_URL: authUrl } : {} },
        require: (name: string) => {
            assert.ok(name in modules, `unexpected import ${name}`);
            return modules[name];
        },
    });
    return exports;
}

test("requests from another site or a sibling subdomain are rejected", async () => {
    const cases: Record<string, string>[] = [
        { "sec-fetch-site": "cross-site" },
        { "sec-fetch-site": "same-site" },
        { origin: "https://foreign.test", host: "vintrack.test" },
        { origin: "https://other.vintrack.test", host: "vintrack.test" },
        { origin: "null", host: "vintrack.test" },
    ];
    for (const headers of cases) {
        const response = await load(
            headers,
            "https://vintrack.test",
        ).rejectForeignOrigin();
        assert.equal(response?.status, 403, JSON.stringify(headers));
    }
});

test("the dashboard's own origin and non-browser clients pass", async () => {
    const cases: [Record<string, string>, string | undefined][] = [
        [{}, "https://vintrack.test"],
        [{ "sec-fetch-site": "same-origin" }, "https://vintrack.test"],
        [
            { origin: "https://vintrack.test", host: "internal:3000" },
            "https://vintrack.test",
        ],
        [
            { origin: "http://localhost:3000", host: "localhost:3000" },
            undefined,
        ],
        [
            {
                origin: "https://self-hosted.test",
                host: "internal:3000",
                "x-forwarded-host": "self-hosted.test",
            },
            undefined,
        ],
    ];
    for (const [headers, authUrl] of cases) {
        assert.equal(
            await load(headers, authUrl).rejectForeignOrigin(),
            null,
            JSON.stringify(headers),
        );
    }
});
