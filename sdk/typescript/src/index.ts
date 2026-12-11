/**
 * TypeScript client of Verdict, the decision runtime of Policy Manager.
 *
 *     const pm = new Client("http://127.0.0.1:8080", { apiKey });
 *     try {
 *       const d = await pm.decide({ policy: "refund-approval", input: { amount: 40 } });
 *       if (d.is("APPROVE") && !d.advisory) { ... }
 *     } catch (e) {
 *       // no decision: never treat this as a yes
 *     }
 *
 * A call resolves to a Decision only when the runtime sent one. Everything
 * else rejects with PolicyManagerError: a refused request, a timeout, a
 * connection that failed, an answer that is not a decision.
 *
 * Only web-standard APIs are used (fetch, AbortController, URL), so the
 * module runs on Node.js 18 and later, Deno, Bun and browsers.
 */

/** The policy decided: outcome is set. */
export const FIRED = "FIRED";
/** Nothing in the policy applies to this input. */
export const NOT_APPLICABLE = "NOT_APPLICABLE";
/** The policy could not be evaluated. */
export const INDETERMINATE = "INDETERMINATE";
/** The policy hands the decision to a person. */
export const ESCALATE = "ESCALATE";

export type Status = typeof FIRED | typeof NOT_APPLICABLE | typeof INDETERMINATE | typeof ESCALATE;

/** No answer: the connection failed or the deadline passed. */
export const TRANSPORT = "TRANSPORT";
/** An answer that is neither a decision nor an error of the runtime. */
export const BAD_RESPONSE = "BAD_RESPONSE";

const MAX_RESPONSE_BYTES = 16 * 1024 * 1024;
const STATUSES: readonly string[] = [FIRED, NOT_APPLICABLE, INDETERMINATE, ESCALATE];

/** Any JSON value. */
export type Json = null | boolean | number | string | Json[] | { [key: string]: Json };

/**
 * A request that got no decision.
 *
 * code is a code of the runtime's error model (MALFORMED_REQUEST,
 * UNAUTHENTICATED, POLICY_NOT_FOUND, ...), or TRANSPORT or BAD_RESPONSE.
 * status is the HTTP status, 0 when there was no answer.
 */
export class PolicyManagerError extends Error {
  readonly code: string;
  readonly status: number;

  constructor(code: string, message: string, status = 0, options?: { cause?: unknown }) {
    super(status ? `${code} (HTTP ${status}): ${message}` : `${code}: ${message}`, options);
    this.name = "PolicyManagerError";
    this.code = code;
    this.status = status;
  }
}

/** What is asked. Without version, the active version of the policy answers. */
export interface DecideRequest {
  policy: string;
  input: { [key: string]: unknown };
  version?: number;
}

/** The trace of a decision. Fields this type does not name are kept. */
export interface Trace {
  policy: string;
  version: number;
  mode: string;
  bundle?: string;
  [key: string]: unknown;
}

function isObject(v: unknown): v is { [key: string]: unknown } {
  return typeof v === "object" && v !== null && !Array.isArray(v);
}

function same(a: unknown, b: unknown): boolean {
  if (a === b) return true;
  if (Array.isArray(a) && Array.isArray(b)) {
    return a.length === b.length && a.every((v, i) => same(v, b[i]));
  }
  if (isObject(a) && isObject(b)) {
    const ka = Object.keys(a);
    return ka.length === Object.keys(b).length && ka.every((k) => Object.hasOwn(b, k) && same(a[k], b[k]));
  }
  return false;
}

/** The answer of the runtime (the output contract). */
export class Decision {
  readonly status: Status;
  /** undefined unless status is FIRED. */
  readonly outcome: Json | undefined;
  readonly reason: string;
  readonly obligations: Array<{ [key: string]: Json }>;
  /** The whole trace as the runtime sent it. */
  readonly trace: Trace;

  /** Builds a Decision from a document of the output contract, or throws BAD_RESPONSE. */
  constructor(document: unknown, httpStatus = 200) {
    const bad = (what: string) =>
      new PolicyManagerError(BAD_RESPONSE, "the answer is not a decision: " + what, httpStatus);
    if (!isObject(document)) throw bad("not an object");
    if (typeof document.status !== "string" || !STATUSES.includes(document.status)) throw bad("unknown status");
    this.status = document.status as Status;
    this.outcome = document.outcome === null ? undefined : (document.outcome as Json | undefined);
    if (this.status === FIRED && this.outcome === undefined) throw bad("FIRED without an outcome");
    this.reason = typeof document.reason === "string" ? document.reason : "";
    if (!Array.isArray(document.obligations) || !document.obligations.every(isObject)) throw bad("no obligations");
    this.obligations = document.obligations as Array<{ [key: string]: Json }>;
    const trace = document.trace;
    if (
      !isObject(trace) ||
      typeof trace.policy !== "string" ||
      trace.policy === "" ||
      typeof trace.version !== "number" ||
      !Number.isInteger(trace.version) ||
      typeof trace.mode !== "string"
    ) {
      throw bad("a trace without policy, version or mode");
    }
    this.trace = trace as Trace;
  }

  get policy(): string {
    return this.trace.policy;
  }

  get version(): number {
    return this.trace.version;
  }

  /** enforce, advisory or shadow. */
  get mode(): string {
    return this.trace.mode;
  }

  get bundle(): string {
    return typeof this.trace.bundle === "string" ? this.trace.bundle : "";
  }

  get fired(): boolean {
    return this.status === FIRED;
  }

  /** An advisory version answered: the decision is advice. */
  get advisory(): boolean {
    return this.mode === "advisory";
  }

  /**
   * True only for a fired decision with this outcome. Outcomes are compared
   * as JSON values, so true is not 1 and "1" is not 1.
   *
   * A Decision is an object, and so always truthy: `if (decision)` says
   * nothing. Use this method.
   */
  is(outcome: unknown): boolean {
    return this.status === FIRED && this.outcome !== undefined && same(this.outcome, outcome);
  }
}

export interface ClientOptions {
  /** Sent as a bearer token. */
  apiKey?: string;
  /** For one call, in milliseconds. Default 2000. */
  timeoutMs?: number;
  /** Replaces the global fetch, for a custom agent or TLS configuration. */
  fetch?: typeof fetch;
}

/**
 * Calls one runtime over its HTTP decision interface.
 *
 * Redirects are not followed: the key and the input go to baseUrl and
 * nowhere else. Nothing is retried.
 */
export class Client {
  readonly #base: string;
  readonly #key: string | undefined;
  readonly #timeout: number;
  readonly #fetch: typeof fetch;

  constructor(baseUrl: string, options: ClientOptions = {}) {
    let url: URL;
    try {
      url = new URL(baseUrl);
    } catch {
      throw new TypeError(`${JSON.stringify(baseUrl)} is not an http or https URL`);
    }
    if ((url.protocol !== "http:" && url.protocol !== "https:") || !url.hostname) {
      throw new TypeError(`${JSON.stringify(baseUrl)} is not an http or https URL`);
    }
    if (url.username || url.password) {
      throw new TypeError("the URL of the runtime must not carry credentials: use apiKey");
    }
    this.#base = url.origin + url.pathname.replace(/\/+$/, "");
    this.#key = options.apiKey || undefined;
    this.#timeout = options.timeoutMs ?? 2000;
    if (!(this.#timeout > 0)) throw new TypeError("timeoutMs must be greater than zero");
    const f = options.fetch ?? globalThis.fetch;
    if (typeof f !== "function") throw new TypeError("there is no fetch in this environment: pass one in options.fetch");
    this.#fetch = f;
  }

  static #wire(request: DecideRequest): { [key: string]: unknown } {
    if (!isObject(request)) throw new TypeError("a request is an object with policy, input and optionally version");
    for (const k of Object.keys(request)) {
      if (k !== "policy" && k !== "input" && k !== "version") throw new TypeError(`a request has no field ${k}`);
    }
    if (typeof request.policy !== "string") throw new TypeError("policy must be a string");
    if (!isObject(request.input)) throw new TypeError("input must be an object");
    const body: { [key: string]: unknown } = { policy: request.policy, input: request.input };
    if (request.version !== undefined) {
      if (typeof request.version !== "number" || !Number.isSafeInteger(request.version)) {
        throw new TypeError("version must be an integer or undefined");
      }
      body.version = request.version;
    }
    return body;
  }

  async #post(path: string, body: unknown): Promise<{ status: number; document: { [key: string]: unknown } }> {
    let data: string;
    try {
      data = JSON.stringify(body);
    } catch (e) {
      throw new PolicyManagerError(BAD_RESPONSE, "the request cannot be written as JSON: " + String(e), 0, { cause: e });
    }
    const headers: { [key: string]: string } = { "Content-Type": "application/json", Accept: "application/json" };
    if (this.#key) headers.Authorization = "Bearer " + this.#key;

    const abort = new AbortController();
    const timer = setTimeout(() => abort.abort(), this.#timeout);
    let status = 0;
    let raw: string;
    try {
      const response = await this.#fetch(this.#base + path, {
        method: "POST",
        headers,
        body: data,
        redirect: "manual",
        signal: abort.signal,
      });
      status = response.status;
      raw = await Client.#read(response, status);
    } catch (e) {
      if (e instanceof PolicyManagerError) throw e;
      const why = abort.signal.aborted ? "timeout" : e instanceof Error ? describe(e) : String(e);
      throw new PolicyManagerError(TRANSPORT, "the runtime did not answer: " + why, status, { cause: e });
    } finally {
      clearTimeout(timer);
    }

    let document: unknown;
    try {
      document = JSON.parse(raw);
    } catch {
      document = undefined;
    }
    if (status !== 200) {
      const error = isObject(document) ? document.error : undefined;
      if (isObject(error) && typeof error.code === "string" && error.code !== "") {
        throw new PolicyManagerError(error.code, typeof error.message === "string" ? error.message : "", status);
      }
      throw new PolicyManagerError(
        BAD_RESPONSE,
        "the answer is not an error of the runtime; is this the address of a Verdict?",
        status,
      );
    }
    if (!isObject(document)) throw new PolicyManagerError(BAD_RESPONSE, "the answer is not a JSON object", status);
    return { status, document };
  }

  // Reads the body, and gives up when it is larger than the limit.
  static async #read(response: Response, status: number): Promise<string> {
    const tooLarge = () => new PolicyManagerError(BAD_RESPONSE, "the answer is larger than 16 MiB", status);
    if (!response.body) {
      const text = await response.text();
      if (text.length > MAX_RESPONSE_BYTES) throw tooLarge();
      return text;
    }
    const reader = response.body.getReader();
    const decoder = new TextDecoder("utf-8");
    let text = "";
    let size = 0;
    for (;;) {
      const { done, value } = await reader.read();
      if (done) break;
      size += value.byteLength;
      if (size > MAX_RESPONSE_BYTES) {
        await reader.cancel().catch(() => undefined);
        throw tooLarge();
      }
      text += decoder.decode(value, { stream: true });
    }
    return text + decoder.decode();
  }

  /**
   * One decision. Rejects with PolicyManagerError when there is no
   * decision, and with TypeError when the request is not one.
   */
  async decide(request: DecideRequest): Promise<Decision> {
    const { status, document } = await this.#post("/v1/decide", Client.#wire(request));
    return new Decision(document, status);
  }

  /**
   * Several decisions in one call, all against the same bundle. The
   * runtime needs interfaces.http.endpoints.batch.
   *
   * The result has one entry per request, in order: a Decision, or the
   * PolicyManagerError a single request would have been rejected with. It
   * is returned, not thrown, so check each entry. An error of the call as
   * a whole rejects.
   */
  async decideBatch(requests: readonly DecideRequest[]): Promise<Array<Decision | PolicyManagerError>> {
    if (!Array.isArray(requests)) throw new TypeError("requests must be an array");
    const wire = requests.map((r) => Client.#wire(r));
    const { status, document } = await this.#post("/v1/decide/batch", { requests: wire });
    const results = document.results;
    if (!Array.isArray(results) || results.length !== wire.length) {
      throw new PolicyManagerError(BAD_RESPONSE, "the answer does not have one result for each request", status);
    }
    return results.map((entry: unknown) => {
      if (isObject(entry) && entry.output !== undefined && entry.output !== null) {
        try {
          return new Decision(entry.output, status);
        } catch (e) {
          if (e instanceof PolicyManagerError) return e;
          throw e;
        }
      }
      const error = isObject(entry) ? entry.error : undefined;
      if (isObject(error) && typeof error.code === "string" && error.code !== "") {
        return new PolicyManagerError(error.code, typeof error.message === "string" ? error.message : "");
      }
      return new PolicyManagerError(BAD_RESPONSE, "a result that is neither an output nor an error", status);
    });
  }
}

// fetch hides the reason of a failure in cause.
function describe(e: Error): string {
  const cause = (e as { cause?: unknown }).cause;
  if (cause instanceof Error && cause.message) return `${e.message}: ${cause.message}`;
  return e.message;
}
