// Client of the Studio API (spec/studio-api.openapi.yaml).

export interface Issue { severity: 'error' | 'warning'; code: string; path: string; message: string; line?: number; column?: number }
export interface Validation { valid: boolean; issues: Issue[] }
export type Doc = Record<string, any>;
export interface Draft { id: string; revision: number; basedOnVersion?: number; document: Doc; updatedAt?: string; validation: Validation }
export interface PolicySummary { id: string; namespace?: string; description?: string; owner?: string; scopeKind?: string; latestVersion?: number; hasDraft: boolean; draftValid?: boolean; updatedAt?: string; deployed?: { environment: string; version: number; mode: string; answering?: number }[] }
export interface VersionSummary { id: string; version: number; publishedAt: string; bundle: string; mode: string }
export interface Version extends VersionSummary { document: Doc }
export interface Profile { id: string; name: string; description: string; builtIn: boolean; template: Doc; authorMustSet?: { field: string; hint: string; example: unknown }[] }
// A node that refers to another policy also carries that policy's own trace.
export interface TraceNode {
  rule: string; status: string; skipped?: boolean; error?: string;
  policy?: string; version?: number; defaultApplied?: boolean; onIndeterminateApplied?: boolean; evaluated?: TraceNode[];
  evaluator?: string; evaluatorType?: string; scores?: Record<string, number>;
}
export interface SharedOutcomeType { name: string; description?: string; kind: 'enum' | 'value'; values?: string[]; closed?: string; open?: string; schema?: Doc }
export interface Output {
  status: 'FIRED' | 'NOT_APPLICABLE' | 'INDETERMINATE' | 'ESCALATE';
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

export interface SignIn { authorizationEndpoint: string; clientId: string; scopes: string }
export interface AuthInfo { mode: 'token' | 'oidc' | 'none'; signIn?: SignIn }
export interface Session { token?: string; expiresAt?: string; actor: string; roles: string[]; permissions: string[]; namespacePermissions?: Record<string, string[]> }
export interface Namespace { id: string; description?: string; constraints?: { defaultOutcome?: unknown[]; indeterminateOutcome?: unknown[]; modes?: string[] } }
export type Permission = 'read' | 'write' | 'publish' | 'audit' | 'review' | 'configure';
export interface Review {
  id: number; kind: 'publish' | 'promote'; policy: string; namespace?: string; revision?: number; version?: number; environment?: string;
  status: 'pending' | 'approved' | 'rejected' | 'withdrawn' | 'outdated'; requestedBy: string; requestedAt: string; comment?: string;
  authors?: string[]; decidedBy?: string; decidedAt?: string; reason?: string; agentEnforcement?: boolean;
}
// A publish or a promotion answers with the change, or with the review it now waits for.
export function isReview(v: unknown): v is Review { return typeof v === 'object' && v !== null && 'requestedBy' in v; }
export interface Runtime {
  id: string; environment: string; status: 'healthy' | 'behind' | 'failing' | 'silent';
  bundle?: string; expectedBundle?: string; lastSeen: string; startedAt?: string; pollSeconds?: number;
  push?: 'connected' | 'disconnected'; lastError?: string; rollout?: 'new' | 'stable';
}
export interface DecisionSummary {
  id: string; time: string; environment: string; runtime?: string; policy: string; version: number; status: string; outcome?: string;
  mode?: string; shadow: boolean; differs: boolean; interface?: string; caller?: string; latencyMicros: number;
}
export interface DecisionRecord {
  input?: Record<string, unknown>; output: Output; bundle?: string; decidedBy?: string[];
  answered?: { version: number; status: string; outcome?: unknown; differs: boolean };
}
export interface Override {
  decision: string; policy: string; version: number; environment: string; decisionTime: string; recorded: ReplayAnswer; decidedBy: string[];
  outcome?: unknown; reason: string; person?: string; actor: string; time: string;
}
export interface StoredDecision extends DecisionSummary { receivedAt: string; record: DecisionRecord; override?: Override }
export interface RuleStats { rule: string; inVersion: boolean; evaluated: number; fired: number; decided: number; overruled: number; indeterminate: number; overridden: number }
export interface VersionCount { version: number; decisions: number; differs?: number }
export interface Analytics {
  policy: string; rulesOf: number; decisions: number; truncated: boolean; oldest?: string; newest?: string;
  statuses: Record<string, number>; versions: VersionCount[];
  byRules: number; byDefault: number; byOnIndeterminate: number; unanswered: number; unattributed: number;
  rules: RuleStats[]; neverDecided: string[];
  shadow: { decisions: number; differs: number; versions: VersionCount[]; transitions: { from: string; to: string; count: number }[] };
  overrides: { count: number; recent: Override[] };
}
export interface DecisionFilter { policy?: string; status?: string; outcome?: string; shadow?: boolean; differs?: boolean; from?: string; to?: string; before?: string; limit?: number }
export interface ReplayAnswer { version?: number; status: string; outcome?: unknown; reason?: string }
export interface ReplayReport {
  target: { kind: 'version' | 'draft' | 'document'; version?: number; revision?: number };
  replayed: number; changed: number; unchanged: number; skippedNoInput: number; skippedRedacted: number; truncated: boolean;
  oldest?: string; newest?: string; transitions: { from: string; to: string; count: number }[];
  changes: { decision: string; time: string; environment: string; input: Record<string, unknown>; recorded: ReplayAnswer; replayed: ReplayAnswer }[];
}
export interface Rollout {
  share: number; bundle: string; stableBundle: string; startedAt: string; startedBy: string; runtimesInShare: number; runtimesOutside: number;
}
export interface Environment { name: string; policies: number; bundle?: string; updatedAt?: string; initialShare?: number; rollout?: Rollout }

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
export function hasToken() { return sessionStorage.getItem(TOKEN_KEY) !== null; }

// What the signed-in user may do (spec/roles.yaml). The API enforces it;
// the UI uses it to leave out what would be refused.
let permissions: string[] = [];
let inNamespace: Record<string, string[]> = {};
// The namespace of the policy on screen: undefined while none is open.
let current: string | undefined;
export function setPermissions(p: string[], byNamespace: Record<string, string[]> = {}) { permissions = p; inNamespace = byNamespace; }
export function setCurrentNamespace(ns: string | undefined) { current = ns; }
// can says whether the user holds a permission for the policy on screen,
// or, while none is open, anywhere at all. A role may be limited to one
// namespace (role@namespace).
export function can(p: Permission): boolean { return current === undefined ? canAnywhere(p) : canIn(p, current); }
// canIn: for the policies of one namespace ('' for those that have none).
export function canIn(p: Permission, namespace: string): boolean {
  return permissions.includes(p) || (inNamespace[namespace] ?? []).includes(p);
}
// canAnywhere: everywhere or in at least one namespace.
export function canAnywhere(p: Permission): boolean {
  return permissions.includes(p) || Object.values(inNamespace).some(l => l.includes(p));
}
// canEverywhere: held without a namespace limit.
export function canEverywhere(p: Permission): boolean { return permissions.includes(p); }

async function call<T>(method: string, path: string, body?: unknown, signingIn = false): Promise<T> {
  const headers: Record<string, string> = {};
  const token = sessionStorage.getItem(TOKEN_KEY);
  if (token && !signingIn) headers['Authorization'] = `Bearer ${token}`;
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
    if (resp.status === 401 && !signingIn) onUnauthenticated();
    throw new ApiError(resp.status, e?.code ?? 'INTERNAL', e?.message ?? `Studio answered ${resp.status}`, e?.details);
  }
  return data as T;
}

export const api = {
  getAuth: () => call<AuthInfo>('GET', '/v1/auth', undefined, true),
  redeem: (code: string, codeVerifier: string, redirectUri: string, nonce: string) => call<Session>('POST', '/v1/auth/token', { code, codeVerifier, redirectUri, nonce }, true),
  getSession: () => call<Session>('GET', '/v1/session'),
  listPolicies: (q: string, namespace?: string) => {
    const params = new URLSearchParams();
    if (q) params.set('q', q);
    if (namespace !== undefined) params.set('namespace', namespace);
    const query = params.toString();
    return call<{ policies: PolicySummary[] }>('GET', `/v1/policies${query ? `?${query}` : ''}`).then(r => r.policies);
  },
  listOutcomeTypes: () => call<{ outcomeTypes: SharedOutcomeType[] }>('GET', '/v1/outcome-types').then(r => r.outcomeTypes),
  listNamespaces: () => call<{ namespaces: Namespace[] }>('GET', '/v1/namespaces').then(r => r.namespaces),
  getPolicy: (id: string) => call<PolicySummary>('GET', `/v1/policies/${id}`),
  createPolicy: (document: Doc) => call<Draft>('POST', '/v1/policies', { document }),
  getDraft: (id: string) => call<Draft>('GET', `/v1/policies/${id}/draft`),
  saveDraft: (id: string, document: Doc, revision: number) => call<Draft>('PUT', `/v1/policies/${id}/draft`, { document, revision }),
  deleteDraft: (id: string) => call<void>('DELETE', `/v1/policies/${id}/draft`),
  publish: (id: string, revision: number, comment?: string) => call<VersionSummary | Review>('POST', `/v1/policies/${id}/publish`, { revision, ...(comment ? { comment } : {}) }),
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
  listEnvironments: () => call<{ environments: Environment[] }>('GET', '/v1/environments').then(r => r.environments),
  raiseRollout: (environment: string, share: number) => call<Environment>('POST', `/v1/environments/${environment}/rollout`, { share }),
  rollBackEnvironment: (environment: string) => call<Environment>('POST', `/v1/environments/${environment}/rollback`),
  promote: (id: string, version: number, environment: string) => call<{ bundle: string } | Review>('POST', `/v1/policies/${id}/promote`, { version, environment }),
  listReviews: (policy?: string, status?: string) => {
    const params = new URLSearchParams();
    if (policy) params.set('policy', policy);
    if (status) params.set('status', status);
    const query = params.toString();
    return call<{ reviews: Review[]; required: boolean }>('GET', `/v1/reviews${query ? `?${query}` : ''}`);
  },
  approveReview: (id: number, reason?: string) => call<{ review: Review }>('POST', `/v1/reviews/${id}/approve`, reason ? { reason } : {}),
  rejectReview: (id: number, reason: string) => call<Review>('POST', `/v1/reviews/${id}/reject`, { reason }),
  withdrawReview: (id: number) => call<Review>('POST', `/v1/reviews/${id}/withdraw`),
  listDecisions: (f: DecisionFilter) => {
    const params = new URLSearchParams();
    for (const [k, v] of Object.entries(f)) if (v !== undefined && v !== '') params.set(k, String(v));
    return call<{ decisions: DecisionSummary[]; enabled: boolean; retentionSeconds: number }>('GET', `/v1/decisions?${params}`);
  },
  getDecision: (id: string) => call<StoredDecision>('GET', `/v1/decisions/${encodeURIComponent(id)}`),
  putOverride: (decision: string, body: { reason: string; outcome?: unknown }) => call<Override>('PUT', `/v1/decisions/${encodeURIComponent(decision)}/override`, body),
  deleteOverride: (decision: string) => call<void>('DELETE', `/v1/decisions/${encodeURIComponent(decision)}/override`),
  analytics: (id: string, f: { version?: number; from?: string }) => {
    const params = new URLSearchParams();
    if (f.version) params.set('version', String(f.version));
    if (f.from) params.set('from', f.from);
    return call<Analytics>('GET', `/v1/policies/${id}/analytics?${params}`);
  },
  replay: (id: string, target: { version: number } | { document: Doc }) => call<ReplayReport>('POST', `/v1/policies/${id}/replay`, target),
  listRuntimes: () => call<{ runtimes: Runtime[] }>('GET', '/v1/runtimes').then(r => r.runtimes),
  listProfiles: () => call<{ profiles: Profile[] }>('GET', '/v1/profiles').then(r => r.profiles),
};
