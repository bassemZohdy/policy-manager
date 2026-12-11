// Driver of the TypeScript SDK for the SDK conformance harness
// (sdk/README.md). Reads one request per line, sends it with the SDK, and
// writes what the SDK returned.
//
// It imports the TypeScript source directly, which Node.js does from
// version 22.18 on.
import { createInterface } from "node:readline";
import { Client, Decision, PolicyManagerError } from "./src/index.ts";

// Whether the typed API can say this request at all.
function expressible(request) {
  if (typeof request !== "object" || request === null || Array.isArray(request)) return false;
  if (Object.keys(request).some((k) => !["policy", "version", "input"].includes(k))) return false;
  if (typeof request.policy !== "string") return false;
  if (typeof request.input !== "object" || request.input === null || Array.isArray(request.input)) return false;
  return !("version" in request) || Number.isSafeInteger(request.version);
}

async function answer(message) {
  const client = new Client(message.baseUrl || process.env.PM_SDK_BASE_URL, {
    apiKey: message.apiKey || process.env.PM_SDK_API_KEY,
  });
  const request = message.request;
  if (!expressible(request)) return { notExpressible: true };
  let result;
  try {
    if (message.op === "decide") result = await client.decide(request);
    else if (message.op === "batch") result = (await client.decideBatch([request]))[0];
    else return { error: { code: "DRIVER", message: "unknown op" } };
  } catch (e) {
    if (!(e instanceof PolicyManagerError)) throw e;
    result = e;
  }
  if (result instanceof PolicyManagerError) return { error: { code: result.code, message: result.message } };
  if (!(result instanceof Decision)) throw new Error("the SDK returned neither a decision nor an error");
  // The output is written from what a program reads, so that a field the
  // SDK got wrong fails a vector.
  const output = {
    status: result.status,
    obligations: result.obligations,
    trace: { ...result.trace, policy: result.policy, version: result.version, mode: result.mode, bundle: result.bundle },
  };
  if (result.outcome !== undefined) output.outcome = result.outcome;
  if (result.reason) output.reason = result.reason;
  return { output };
}

console.log(JSON.stringify({ ready: true, sdk: "typescript" }));
for await (const line of createInterface({ input: process.stdin })) {
  let reply;
  try {
    reply = await answer(JSON.parse(line));
  } catch (e) {
    // The harness must get a line back, whatever happens.
    reply = { error: { code: "DRIVER", message: String(e) } };
  }
  console.log(JSON.stringify(reply));
}
