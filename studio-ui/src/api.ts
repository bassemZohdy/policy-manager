// Client of the Studio API (spec/studio-api.openapi.yaml).

export interface Issue { severity: 'error' | 'warning'; code: string; path: string; message: string; line?: number; column?: number }
export interface Validation { valid: boolean; issues: Issue[] }
export type Doc = Record<string, any>;
export interface Draft { id: string; revision: number; basedOnVersion?: number; document: Doc; updatedAt?: string; validation: Validation }
export interface PolicySummary { id: string; description?: string; owner?: string; scopeKind?: string; latestVersion?: number; hasDraft: boolean; draftValid?: boolean; updatedAt?: string }
export interface VersionSummary { id: string; version: number; publishedAt: string; bundle: string }
export interface Version extends VersionSummary { document: Doc }
export interface Profile { id: string; name: string; description: string; builtIn: boolean; template: Doc; authorMustSet?: { field: string; hint: string; example: unknown }[] }
export interface TraceNode { rule: string; status: string; skipped?: boolean; error?: string }
export interface Output {
  status: 'FIRED' | 'NOT_APPLICABLE' | 'INDETERMINATE';
  outcome?: unknown;
  reason?: string;
  obligations: Record<string, unknown>[];
  trace: {
    policy: string; version: number; bundle: string; mode: string; defaultApplied: boolean; onIndeterminateApplied: boolean;
    evaluated: TraceNode[]; indeterminate?: { cause: string; rule?: string; message?: string };
  };
}

export interface TestCase { name: string; input: Record<string, unknown>; expect: Record<string, unknown> }
export interface TestReport { passed: boolean; total: number; failed: number; results: { name: string; passed: boolean; failures?: string[]; output: Output }[] }
export interface Change { path: string; op: 'added' | 'removed' | 'changed' | 'moved'; from?: unknown; to?: unknown }

export interface AuditEntry { seq: number; time: string; actor: string; action: string; policy: string; details?: Record<string, unknown> }

export class ApiError extends Error {
  constructor(public status: number, public code: string, message: string, public details?: { issues?: Issue[] }) {
    super(message);
  }
}

const TOKEN_KEY = 'pm.studio.token';
let onUnauthenticated: () => void = () => {};

export function setUnauthenticatedHandler(fn: () => void) { onUnauthenticated = fn; }
export function setToken(token: string) { sessionStorage.setItem(TOKEN_KEY, token); }
export function clearToken() { sessionStorage.removeItem(TOKEN_KEY); }

async function call<T>(method: string, path: string, body?: unknown): Promise<T> {
  const headers: Record<string, string> = {};
  const token = sessionStorage.getItem(TOKEN_KEY);
  if (token) headers['Authorization'] = `Bearer ${token}`;
  if (body !== undefined) headers['Content-Type'] = 'application/json';
  let resp: Response;
  try {
    resp = await fetch(path, { method, headers, body: body === undefined ? undefined : JSON.stringify(body) });
  } catch {
    throw new ApiError(0, 'NETWORK', 'Studio could not be reached. Check that it is running, then try again.');
  }
  if (resp.status === 204) return undefined as T;
  let data: any = null;
  try { data = await resp.json(); } catch { /* handled below */ }
  if (!resp.ok) {
    const e = data?.error;
    if (resp.status === 401) onUnauthenticated();
    throw new ApiError(resp.status, e?.code ?? 'INTERNAL', e?.message ?? `Studio answered ${resp.status}`, e?.details);
  }
  return data as T;
}

export const api = {
  listPolicies: (q: string) => call<{ policies: PolicySummary[] }>('GET', `/v1/policies${q ? `?q=${encodeURIComponent(q)}` : ''}`).then(r => r.policies),
  getPolicy: (id: string) => call<PolicySummary>('GET', `/v1/policies/${id}`),
  createPolicy: (document: Doc) => call<Draft>('POST', '/v1/policies', { document }),
  getDraft: (id: string) => call<Draft>('GET', `/v1/policies/${id}/draft`),
  saveDraft: (id: string, document: Doc, revision: number) => call<Draft>('PUT', `/v1/policies/${id}/draft`, { document, revision }),
  deleteDraft: (id: string) => call<void>('DELETE', `/v1/policies/${id}/draft`),
  publish: (id: string, revision: number) => call<VersionSummary>('POST', `/v1/policies/${id}/publish`, { revision }),
  listVersions: (id: string) => call<{ versions: VersionSummary[] }>('GET', `/v1/policies/${id}/versions`).then(r => r.versions),
  getVersion: (id: string, version: number) => call<Version>('GET', `/v1/policies/${id}/versions/${version}`),
  validate: (document: Doc) => call<Validation>('POST', '/v1/validate', { document }),
  testRun: (document: Doc, input: Record<string, unknown>) => call<{ output: Output }>('POST', '/v1/test-run', { document, input }).then(r => r.output),
  getTests: (id: string) => call<{ tests: TestCase[] }>('GET', `/v1/policies/${id}/tests`).then(r => r.tests),
  putTests: (id: string, tests: TestCase[]) => call<{ tests: TestCase[] }>('PUT', `/v1/policies/${id}/tests`, { tests }).then(r => r.tests),
  runTests: (id: string) => call<TestReport>('POST', `/v1/policies/${id}/tests/run`),
  diff: (id: string, from: string, to: string) => call<{ changes: Change[] }>('GET', `/v1/policies/${id}/diff?from=${encodeURIComponent(from)}&to=${encodeURIComponent(to)}`).then(r => r.changes),
  rollback: (id: string, version: number, revision?: number) => call<Draft>('POST', `/v1/policies/${id}/rollback`, revision === undefined ? { version } : { version, revision }),
  listAudit: (id: string) => call<{ entries: AuditEntry[] }>('GET', `/v1/audit?policy=${encodeURIComponent(id)}&limit=50`).then(r => r.entries),
  listProfiles: () => call<{ profiles: Profile[] }>('GET', '/v1/profiles').then(r => r.profiles),
};
