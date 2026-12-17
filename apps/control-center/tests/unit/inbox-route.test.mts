import test from "node:test";
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import vm from "node:vm";
import ts from "typescript";

type Handler = (...args: unknown[]) => Promise<Response>;

class NextResponse extends Response {
    static json = Response.json;
}

function loadInboxRoute(forwarded: string[]) {
    const exports: Record<string, Handler> = {};
    const source = ts.transpileModule(
        readFileSync(
            new URL(
                "../../src/app/api/messages/inbox/route.ts",
                import.meta.url,
            ),
            "utf8",
        ),
        {
            compilerOptions: {
                module: ts.ModuleKind.CommonJS,
                target: ts.ScriptTarget.ES2022,
            },
        },
    ).outputText;
    const modules: Record<string, unknown> = {
        "@/auth": { auth: async () => ({ user: { id: "synthetic-member" } }) },
        "@/lib/features.server": { guardApiFeature: async () => null },
        "next/server": { NextResponse },
    };
    vm.runInNewContext(source, {
        exports,
        require: (name: string) => {
            assert.ok(name in modules, `unexpected import ${name}`);
            return modules[name];
        },
        process: { env: {} },
        console,
        URL,
        URLSearchParams,
        fetch: async (url: string) => {
            forwarded.push(url);
            return Response.json({ conversations: [] });
        },
    });
    return exports;
}

test("inbox route forwards only a well-formed cursor and page size", async () => {
    const forwarded: string[] = [];
    const route = loadInboxRoute(forwarded);
    const call = (query: string) =>
        route.GET({ nextUrl: { searchParams: new URLSearchParams(query) } });

    for (const query of [
        "cursor=",
        "cursor=a%20b",
        "cursor=a%26per_page%3D1",
        "cursor=a%3Fb",
        `cursor=${"a".repeat(513)}`,
    ])
        assert.equal((await call(query)).status, 400, query);
    assert.equal(forwarded.length, 0);

    assert.equal((await call("per_page=25")).status, 200);
    assert.equal(
        (await call("per_page=25&cursor=eyJ9%2B%2Fa_b-c.d%3D%3D&debug=1"))
            .status,
        200,
    );
    assert.equal((await call("per_page=abc&other=1")).status, 200);
    assert.deepEqual(forwarded, [
        "http://localhost:4000/api/messages/inbox?per_page=25",
        "http://localhost:4000/api/messages/inbox?per_page=25&cursor=eyJ9%2B%2Fa_b-c.d%3D%3D",
        "http://localhost:4000/api/messages/inbox",
    ]);
});
