import assert from "node:assert/strict";
import { createServer } from "node:http";
import { after, before, beforeEach, test } from "node:test";
import { BAD_RESPONSE, Client, Decision, PolicyManagerError, TRANSPORT } from "../src/index.ts";

const TRACE = { policy: "access", version: 3, bundle: "sha256:abc", mode: "enforce", evaluated: [{ rule: "admins", status: "FIRED" }] };
const FIRED = { status: "FIRED", outcome: "ALLOW", reason: "Admins may", obligations: [{ type: "log" }], trace: TRACE };

// A stand-in for a Verdict that answers what the test tells it to.
const runtime = { status: 200, body: "", seen: [], hold: false, url: "", server: null };

before(async () => {
  runtime.server = createServer((req, res) => {
    const chunks = [];
    req.on("data", (c) => chunks.push(c));
    req.on("end", () => {
      runtime.seen.push({ path: req.url, headers: req.headers, body: Buffer.concat(chunks).toString() });
      if (runtime.hold) return; // never answers
      const headers = { "Content-Type": "application/json" };
      if ([301, 302, 307].includes(runtime.status)) headers.Location = "http://127.0.0.1:1/elsewhere";
      res.writeHead(runtime.status, headers);
      res.end(runtime.body);
    });
  });
  await new Promise((done) => runtime.server.listen(0, "127.0.0.1", done));
  runtime.url = `http://127.0.0.1:${runtime.server.address().port}`;
});

after(() => {
  runtime.server.closeAllConnections();
  runtime.server.close();
});

beforeEach(() => {
  answer(200, FIRED);
  runtime.seen = [];
  runtime.hold = false;
});

function answer(status, body) {
  runtime.status = status;
  runtime.body = typeof body === "string" || body instanceof Uint8Array ? body : JSON.stringify(body);
}

const client = (options = {}) => new Client(runtime.url + "/", { apiKey: "the-key", ...options });

async function refused(promise, code, status) {
  await assert.rejects(promise, (e) => {
    assert.ok(e instanceof PolicyManagerError, `not a PolicyManagerError: ${e}`);
    assert.equal(e.code, code, e.message);
    if (status !== undefined) assert.equal(e.status, status);
    return true;
  });
}

test("decide", async () => {
  const d = await client().decide({ policy: "access", input: { role: "admin" }, version: 3 });
  assert.ok(d instanceof Decision);
  assert.deepEqual(
    [d.status, d.outcome, d.reason, d.policy, d.version, d.mode, d.bundle],
    ["FIRED", "ALLOW", "Admins may", "access", 3, "enforce", "sha256:abc"],
  );
  assert.deepEqual(d.obligations, [{ type: "log" }]);
  assert.deepEqual(d.trace.evaluated, TRACE.evaluated);
  assert.ok(d.fired && d.is("ALLOW"));
  assert.ok(!d.is("DENY") && !d.is(true) && !d.advisory);

  const [sent] = runtime.seen;
  assert.equal(sent.path, "/v1/decide");
  assert.equal(sent.headers.authorization, "Bearer the-key");
  assert.deepEqual(JSON.parse(sent.body), { policy: "access", input: { role: "admin" }, version: 3 });

  await client().decide({ policy: "access", input: {} });
  assert.ok(!("version" in JSON.parse(runtime.seen[1].body)));
});

test("is() is never true without a decision", async () => {
  for (const status of ["NOT_APPLICABLE", "INDETERMINATE", "ESCALATE"]) {
    answer(200, { status, obligations: [], trace: TRACE, outcome: null });
    const d = await client().decide({ policy: "access", input: {} });
    assert.ok(!d.is("ALLOW") && !d.is(undefined) && !d.is(null), status);
    assert.equal(d.outcome, undefined);
  }
  answer(200, { ...FIRED, outcome: true });
  const yes = await client().decide({ policy: "access", input: {} });
  assert.ok(yes.is(true) && !yes.is(1) && !yes.is("true"));
  answer(200, { ...FIRED, outcome: { tier: "gold", limits: [1, 2] } });
  const object = await client().decide({ policy: "access", input: {} });
  assert.ok(object.is({ limits: [1, 2], tier: "gold" }) && !object.is({ tier: "gold" }));
  answer(200, { ...FIRED, trace: { ...TRACE, mode: "advisory" } });
  assert.ok((await client().decide({ policy: "access", input: {} })).advisory);
});

test("everything that is not a decision rejects", async () => {
  const ask = () => client().decide({ policy: "access", input: {} });
  const notDecisions = [
    "",
    "not json",
    "[]",
    "null",
    {},
    { status: "ALLOW" },
    { status: "FIRED", obligations: [], trace: TRACE },
    { status: "FIRED", outcome: null, obligations: [], trace: TRACE },
    { ...FIRED, obligations: undefined },
    { ...FIRED, trace: undefined },
    { ...FIRED, trace: { ...TRACE, policy: "" } },
    { ...FIRED, trace: { ...TRACE, version: "3" } },
    { ...FIRED, trace: { ...TRACE, mode: undefined } },
    { error: { code: "INTERNAL", message: "a 200 that carries an error" } },
  ];
  for (const body of notDecisions) {
    answer(200, body);
    await refused(ask(), BAD_RESPONSE, 200);
  }
  // A decision with a status that is not 200 is not a decision either.
  for (const status of [201, 204, 400, 401, 404, 500, 503]) {
    answer(status, FIRED);
    await refused(ask(), BAD_RESPONSE, status);
  }
  answer(401, { error: { code: "UNAUTHENTICATED", message: "no" } });
  await refused(ask(), "UNAUTHENTICATED", 401);
  answer(404, { error: { code: "POLICY_NOT_FOUND", message: "no such policy" } });
  await refused(ask(), "POLICY_NOT_FOUND", 404);
  answer(502, "<html>Bad gateway</html>");
  await refused(ask(), BAD_RESPONSE, 502);
});

test("a redirect is not followed", async () => {
  answer(307, FIRED);
  await refused(client().decide({ policy: "access", input: {} }), BAD_RESPONSE);
  assert.equal(runtime.seen.length, 1);
});

test("transport errors", async () => {
  await refused(new Client("http://127.0.0.1:1").decide({ policy: "access", input: {} }), TRANSPORT, 0);
  runtime.hold = true;
  const started = Date.now();
  await assert.rejects(client({ timeoutMs: 150 }).decide({ policy: "access", input: {} }), (e) => {
    assert.equal(e.code, TRANSPORT);
    assert.match(e.message, /timeout/);
    return true;
  });
  assert.ok(Date.now() - started < 2000);
  // A fetch that throws something odd is still an error of the SDK.
  const odd = new Client(runtime.url, { fetch: () => Promise.reject("boom") });
  await refused(odd.decide({ policy: "access", input: {} }), TRANSPORT);
});

test("an answer that is too large is refused", async () => {
  answer(200, Buffer.alloc(16 * 1024 * 1024 + 1, " "));
  await refused(client().decide({ policy: "access", input: {} }), BAD_RESPONSE, 200);
});

test("arguments are checked before anything is sent", async () => {
  const pm = client();
  const wrong = [
    { input: {} },
    { policy: 7, input: {} },
    { policy: "access" },
    { policy: "access", input: [] },
    { policy: "access", input: null },
    { policy: "access", input: {}, version: "3" },
    { policy: "access", input: {}, version: 1.5 },
    { policy: "access", input: {}, versoin: 3 },
    null,
  ];
  for (const request of wrong) {
    await assert.rejects(pm.decide(request), TypeError, JSON.stringify(request));
    await assert.rejects(pm.decideBatch([request]), TypeError, JSON.stringify(request));
  }
  await assert.rejects(pm.decideBatch({ policy: "access", input: {} }), TypeError);
  assert.equal(runtime.seen.length, 0);
  for (const url of ["", "verdict:8080", "ftp://verdict", "http://user:secret@verdict"]) {
    assert.throws(() => new Client(url), TypeError, url);
  }
  assert.throws(() => new Client(runtime.url, { timeoutMs: 0 }), TypeError);
  // A value JSON cannot carry is an error of the SDK, not a crash.
  const loop = {};
  loop.self = loop;
  await refused(pm.decide({ policy: "access", input: loop }), BAD_RESPONSE, 0);
});

test("decideBatch", async () => {
  answer(200, {
    results: [
      { output: FIRED },
      { error: { code: "POLICY_NOT_FOUND", message: "no such policy" } },
      { output: { status: "FIRED" } },
      {},
      { output: null },
    ],
  });
  const requests = Array.from({ length: 5 }, (_, i) => ({ policy: "p" + i, input: { i } }));
  const results = await client().decideBatch(requests);
  assert.equal(results.length, 5);
  assert.ok(results[0] instanceof Decision && results[0].is("ALLOW"));
  assert.deepEqual(results.slice(1).map((r) => r instanceof PolicyManagerError && r.code), [
    "POLICY_NOT_FOUND",
    BAD_RESPONSE,
    BAD_RESPONSE,
    BAD_RESPONSE,
  ]);
  assert.equal(runtime.seen[0].path, "/v1/decide/batch");
  assert.deepEqual(JSON.parse(runtime.seen[0].body), { requests });

  // One result too few must not shift decisions onto other requests.
  answer(200, { results: [{ output: FIRED }] });
  await refused(client().decideBatch(requests), BAD_RESPONSE, 200);
  answer(200, { results: "none" });
  await refused(client().decideBatch(requests), BAD_RESPONSE, 200);
  answer(404, { error: { code: "NOT_FOUND", message: "the batch endpoint is off" } });
  await refused(client().decideBatch(requests), "NOT_FOUND", 404);
  answer(200, { results: [] });
  assert.deepEqual(await client().decideBatch([]), []);
});
