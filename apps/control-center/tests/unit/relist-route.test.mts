import test from "node:test";
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import vm from "node:vm";
import ts from "typescript";

type Handler = (...args: unknown[]) => Promise<Response>;

function load(sourcePath: string, modules: Record<string, unknown>) {
    const exports: Record<string, Handler> = {};
    const source = ts.transpileModule(
        readFileSync(new URL(sourcePath, import.meta.url), "utf8"),
        {
            compilerOptions: {
                module: ts.ModuleKind.CommonJS,
                target: ts.ScriptTarget.ES2022,
            },
        },
    ).outputText;
    vm.runInNewContext(source, {
        exports,
        require: (name: string) => {
            assert.ok(name in modules, `unexpected import ${name}`);
            return modules[name];
        },
        process: { env: {} },
        console,
        URL,
        JSON,
        Number,
    });
    return exports;
}

class NextResponse extends Response {
    static json = Response.json;
}

function relistModules(forwarded: Array<[string, unknown]>) {
    const helper = load("../../src/lib/relist.server.ts", {
        "server-only": {},
        "@/auth": { auth: async () => ({ user: { id: "synthetic-member" } }) },
        "@/lib/features.server": { guardApiFeature: async () => null },
        "next/server": { NextResponse },
    });
    return {
        "@/lib/relist.server": {
            isRelistId: helper.isRelistId,
            parseRelistReport: helper.parseRelistReport,
            forwardRelist: async (path: string, init: unknown) => {
                forwarded.push([path, init]);
                return Response.json({ ok: true });
            },
        },
        "@/lib/request-origin.server": {
            rejectForeignOrigin: async () => null,
        },
        "next/server": { NextResponse },
    };
}

test("relist start forwards only a positive integer item id", async () => {
    const forwarded: Array<[string, unknown]> = [];
    const route = load(
        "../../src/app/api/items/relist/route.ts",
        relistModules(forwarded),
    );
    const start = (body: unknown) => route.POST({ json: async () => body });

    for (const body of [
        null,
        {},
        { item_id: "9001" },
        { item_id: -1 },
        { item_id: 1.5 },
        { item_id: 2 ** 60 },
        { item_id: 9001, executor: "extension" },
        { item_id: 9001, price: 9.99 },
        { item_id: 9001, price: "0" },
        { item_id: 9001, price: "9,99" },
        { item_id: 9001, price: "9.999" },
        { item_id: 9001, price: "-1" },
    ]) {
        assert.equal((await start(body)).status, 400, JSON.stringify(body));
    }
    assert.equal(forwarded.length, 0);

    assert.equal((await start({ item_id: 9001, extra: "x" })).status, 200);
    assert.equal(
        (await start({ item_id: 9002, executor: "browser" })).status,
        200,
    );
    assert.equal(
        (await start({ item_id: 9003, executor: "browser", price: "8.50" }))
            .status,
        200,
    );
    assert.deepEqual(JSON.parse(JSON.stringify(forwarded)), [
        [
            "/api/items/relist",
            { method: "POST", body: { item_id: 9001, executor: "server" } },
        ],
        [
            "/api/items/relist",
            { method: "POST", body: { item_id: 9002, executor: "browser" } },
        ],
        [
            "/api/items/relist",
            {
                method: "POST",
                body: { item_id: 9003, executor: "browser", price: "8.50" },
            },
        ],
    ]);
});

test("relist retry and discard forward only numeric relist ids", async () => {
    const forwarded: Array<[string, unknown]> = [];
    const modules = relistModules(forwarded);
    const retry = load(
        "../../src/app/api/items/relist/[id]/retry/route.ts",
        modules,
    );
    const discard = load(
        "../../src/app/api/items/relist/[id]/route.ts",
        modules,
    );
    const params = (id: string) => ({ params: Promise.resolve({ id }) });

    for (const id of ["../../account/unlink", "7/../8", "0", "-3", "1e3", ""]) {
        assert.equal((await retry.POST({}, params(id))).status, 400, id);
        assert.equal((await discard.DELETE({}, params(id))).status, 400, id);
    }
    assert.equal(forwarded.length, 0);

    await retry.POST({}, params("42"));
    await discard.DELETE({}, params("42"));
    assert.deepEqual(JSON.parse(JSON.stringify(forwarded)), [
        ["/api/items/relist/42/retry", { method: "POST" }],
        ["/api/items/relist/42", { method: "DELETE" }],
    ]);
});

test("browser relist reports forward only fixed fields", async () => {
    const forwarded: Array<[string, unknown]> = [];
    const modules = relistModules(forwarded);
    const claim = load(
        "../../src/app/api/items/relist/[id]/browser/claim/route.ts",
        modules,
    );
    const report = load(
        "../../src/app/api/items/relist/[id]/browser/report/route.ts",
        modules,
    );
    const params = (id: string) => ({ params: Promise.resolve({ id }) });
    const send = (id: string, body: unknown) =>
        report.POST({ json: async () => body }, params(id));

    assert.equal((await claim.POST({}, params("../42"))).status, 400);
    for (const body of [
        null,
        { step: "publish", ok: true },
        { step: "delete" },
        { step: "create", ok: true },
        { step: "create", ok: true, new_item_id: "77" },
        { step: "create", ok: true, new_item_id: -77 },
    ]) {
        assert.equal(
            (await send("42", body)).status,
            400,
            JSON.stringify(body),
        );
    }
    assert.equal((await send("4/2", { step: "delete", ok: true })).status, 400);
    assert.equal(forwarded.length, 0);

    await claim.POST({}, params("42"));
    await send("42", { step: "delete", ok: true, new_item_id: 5, raw: "x" });
    await send("42", { step: "create", ok: true, new_item_id: 77 });
    await send("42", { step: "create", ok: false, error_code: "challenge" });
    await send("42", { step: "delete", ok: false, error_code: "<b>" });
    assert.deepEqual(JSON.parse(JSON.stringify(forwarded)), [
        ["/api/items/relist/42/browser/claim", { method: "POST" }],
        [
            "/api/items/relist/42/browser/report",
            { method: "POST", body: { step: "delete", ok: true } },
        ],
        [
            "/api/items/relist/42/browser/report",
            {
                method: "POST",
                body: { step: "create", ok: true, new_item_id: 77 },
            },
        ],
        [
            "/api/items/relist/42/browser/report",
            {
                method: "POST",
                body: { step: "create", ok: false, error_code: "challenge" },
            },
        ],
        [
            "/api/items/relist/42/browser/report",
            {
                method: "POST",
                body: { step: "delete", ok: false, error_code: "upstream" },
            },
        ],
    ]);
});
