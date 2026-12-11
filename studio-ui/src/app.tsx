import { render } from 'preact';
import type { ComponentChildren } from 'preact';
import { useCallback, useEffect, useRef, useState } from 'preact/hooks';
import { ApiError, api, can, canAnywhere, isReview, canEverywhere, canIn, clearToken, hasToken, setCurrentNamespace, setPermissions, setToken, setUnauthenticatedHandler } from './api';
import { finishSignIn, returning, startSignIn } from './auth';
import type { AuthInfo, Session, TraceNode, DecisionFilter, DecisionSummary, Analytics, Override, ReplayAnswer, ReplayReport, StoredDecision, Environment, Namespace, Review, Runtime, AuditEntry, Change, Doc, Draft, Issue, Output, PolicySummary, Profile, TestCase, TestReport, Validation, Version, VersionSummary } from './api';
import { IssueList, JsonField, SelectField, TextField } from './fields';
import { PolicyForm } from './form';

// ---- routing: /, /new, /policies/:id ---------------------------------

function useRoute(): [string, (to: string) => void] {
  const [path, setPath] = useState(location.pathname);
  useEffect(() => {
    const on = () => setPath(location.pathname);
    addEventListener('popstate', on);
    return () => removeEventListener('popstate', on);
  }, []);
  const go = useCallback((to: string) => { history.pushState(null, '', to); setPath(to); }, []);
  return [path, go];
}

function message(e: unknown): string {
  return e instanceof Error ? e.message : String(e);
}

function when(iso?: string): string {
  if (!iso) return '';
  const d = new Date(iso);
  return isNaN(d.getTime()) ? iso : d.toLocaleString(undefined, { dateStyle: 'medium', timeStyle: 'short' });
}

const shortHash = (h: string) => h.replace('sha256:', '').slice(0, 12);

// ---- sign in ---------------------------------------------------------

function SignIn(props: { onDone: () => void; failed: boolean }) {
  const [value, setValue] = useState('');
  return (
    <main class="signin">
      <form class="card" onSubmit={e => { e.preventDefault(); setToken(value.trim()); props.onDone(); }}>
        <h1>Policy Manager Studio</h1>
        <p>Enter the Studio access token. It is the value of <code>studio.auth.token</code> in this installation's configuration.</p>
        <label for="token">Access token</label>
        <input id="token" type="password" autocomplete="off" value={value} onInput={e => setValue((e.target as HTMLInputElement).value)} />
        {props.failed && <p class="field-error" role="alert">That token was not accepted. Check it and try again.</p>}
        <button type="submit" class="primary" disabled={!value.trim()}>Sign in</button>
      </form>
    </main>
  );
}

// ProviderSignIn is the sign-in screen of mode oidc.
function ProviderSignIn(props: { auth: AuthInfo; problem: string; ended: boolean }) {
  const [error, setError] = useState('');
  const signIn = props.auth.signIn;
  return (
    <main class="signin">
      <div class="card">
        <h1>Policy Manager Studio</h1>
        {signIn
          ? <p>{props.ended ? 'Your session has ended. Sign in again to continue.' : "Sign in with your organisation's account."}</p>
          : <p>Signing in is not available right now: Studio has no sign-in configured, or cannot reach the identity provider. Try again in a moment, or ask whoever runs this Studio.</p>}
        {(props.problem || error) && <p class="field-error" role="alert">{props.problem || error}</p>}
        {signIn
          ? <button type="button" class="primary" onClick={() => startSignIn(signIn).catch(e => setError(message(e)))}>Sign in</button>
          : <button type="button" onClick={() => location.reload()}>Try again</button>}
      </div>
    </main>
  );
}

// ---- policy list -----------------------------------------------------

function PolicyList(props: { go: (to: string) => void; selected?: string; refresh: number }) {
  const [q, setQ] = useState('');
  const [list, setList] = useState<PolicySummary[] | null>(null);
  const [error, setError] = useState('');
  const [namespaces, setNamespaces] = useState<Namespace[]>([]);
  const [only, setOnly] = useState('*'); // '*': every namespace; '': policies without one
  useEffect(() => { api.listNamespaces().then(setNamespaces).catch(() => { /* the list then has no filter */ }); }, []);
  useEffect(() => {
    let live = true;
    const t = setTimeout(() => {
      api.listPolicies(q, only === '*' ? undefined : only).then(l => { if (live) { setList(l); setError(''); } }).catch(e => { if (live) setError(message(e)); });
    }, q ? 200 : 0);
    return () => { live = false; clearTimeout(t); };
  }, [q, only, props.refresh]);
  return (
    <nav class="sidebar" aria-label="Policies">
      <div class="sidebar-head">
        {canAnywhere('write') && <button type="button" class="primary" onClick={() => props.go('/new')}>New policy</button>}
        <label class="visually-hidden" for="search">Search policies</label>
        <input id="search" type="search" placeholder="Search policies" value={q} onInput={e => setQ((e.target as HTMLInputElement).value)} />
        {namespaces.length > 0 && (
          <>
            <label class="visually-hidden" for="namespace-filter">Filter by namespace</label>
            <select id="namespace-filter" value={only} onChange={e => setOnly((e.target as HTMLSelectElement).value)}>
              <option value="*">All namespaces</option>
              {namespaces.filter(n => canIn('read', n.id)).map(n => <option key={n.id} value={n.id}>{n.id}</option>)}
              {canEverywhere('read') && <option value="">No namespace</option>}
            </select>
          </>
        )}
      </div>
      {error && <p class="field-error" role="alert">{error}</p>}
      {list && list.length === 0 && <p class="empty">{q ? 'No policy matches that search.' : only !== '*' ? 'No policy in this namespace.' : (canAnywhere('write') ? 'No policies yet. Create the first one.' : 'No policies yet.')}</p>}
      <ul class="policy-list">
        {(list ?? []).map(p => (
          <li key={p.id}>
            <a href={`/policies/${p.id}`} class={p.id === props.selected ? 'selected' : ''} aria-current={p.id === props.selected ? 'page' : undefined}
              onClick={e => { e.preventDefault(); props.go(`/policies/${p.id}`); }}>
              <span class="policy-id">{p.id}</span>
              <span class="policy-meta">
                {p.namespace && <span class="chip namespace" title={`Namespace ${p.namespace}`}>{p.namespace}</span>}
                {p.latestVersion ? <span class="chip">v{p.latestVersion}</span> : <span class="chip muted">not published</span>}
                {[...new Set((p.deployed ?? []).map(d => d.mode).filter(m => m !== 'enforce'))].map(m => <span key={m} class="chip mode" title={m === 'shadow' ? 'A version in shadow mode is active: it is logged and gives no verdict' : 'The active version is advisory: its answer is not binding'}>{m}</span>)}
                {p.hasDraft && <span class={p.draftValid ? 'chip draft' : 'chip invalid'}>{p.draftValid ? 'draft' : 'draft has errors'}</span>}
              </span>
              {p.description && <span class="policy-desc">{p.description}</span>}
            </a>
          </li>
        ))}
      </ul>
    </nav>
  );
}

// ---- new policy ------------------------------------------------------

// requires says in words what a namespace demands of its policies.
function requires(n: Namespace): string {
  const c = n.constraints ?? {};
  const list = (v: unknown[]) => v.map(x => (typeof x === 'string' ? x : JSON.stringify(x))).join(' or ');
  const parts: string[] = [];
  if (c.defaultOutcome) parts.push(`a default with the outcome ${list(c.defaultOutcome)}`);
  if (c.indeterminateOutcome) parts.push(`the outcome ${list(c.indeterminateOutcome)} when the policy cannot be evaluated`);
  if (c.modes) parts.push(`one of the modes ${c.modes.join(', ')}`);
  return parts.length ? `Policies of ${n.id} need ${parts.join(', and ')}. A draft that does not meet this cannot be published.` : '';
}

function NewPolicy(props: { go: (to: string) => void; created: () => void }) {
  const [profiles, setProfiles] = useState<Profile[] | null>(null);
  const [profileId, setProfileId] = useState('');
  const [id, setId] = useState('');
  const [fields, setFields] = useState<Record<string, unknown>>({});
  const [error, setError] = useState('');
  const [busy, setBusy] = useState(false);
  const [namespaces, setNamespaces] = useState<Namespace[]>([]);
  const [namespace, setNamespace] = useState('');
  useEffect(() => { api.listProfiles().then(setProfiles).catch(e => setError(message(e))); }, []);
  // The namespaces this user may create a policy in.
  useEffect(() => {
    api.listNamespaces().then(all => {
      const mine = all.filter(n => canIn('write', n.id));
      setNamespaces(mine);
      if (!canEverywhere('write') && mine.length > 0) setNamespace(mine[0].id);
    }).catch(e => setError(message(e)));
  }, []);
  const chosen = namespaces.find(n => n.id === namespace);
  const profile = profiles?.find(p => p.id === profileId);
  const choose = (p: Profile) => {
    setProfileId(p.id);
    setFields(Object.fromEntries((p.authorMustSet ?? []).map(f => [f.field, f.example])));
  };
  const idOk = /^[a-z][a-z0-9]*(-[a-z0-9]+)*$/.test(id) && id.length <= 63;
  const create = async (e: Event) => {
    e.preventDefault();
    if (!profile || !idOk) return;
    setBusy(true); setError('');
    try {
      await api.createPolicy({ id, ...(namespace ? { namespace } : {}), ...structuredClone(profile.template), ...fields });
      props.created();
      props.go(`/policies/${id}`);
    } catch (err) {
      setError(err instanceof ApiError && err.code === 'CONFLICT' ? `A policy named ${id} already exists. Choose another id.` : message(err));
    } finally { setBusy(false); }
  };
  return (
    <main class="content">
      <h1>New policy</h1>
      <form onSubmit={create}>
        <section class="card">
          <h2>1. Choose a starting point</h2>
          <p class="section-note">A profile fills in a new policy. The policy then carries every value itself; nothing is inherited later.</p>
          {!profiles && !error && <p class="empty">Loading profiles…</p>}
          <div class="profiles" role="radiogroup" aria-label="Profile">
            {(profiles ?? []).map(p => (
              <label key={p.id} class={p.id === profileId ? 'profile selected' : 'profile'}>
                <input type="radio" name="profile" value={p.id} checked={p.id === profileId} onChange={() => choose(p)} />
                <span class="profile-name">{p.name}</span>
                <span class="profile-desc">{p.description}</span>
              </label>
            ))}
          </div>
        </section>
        <section class="card">
          <h2>2. Name it</h2>
          <TextField label="Policy id" code value={id} onChange={v => setId(v.trim())} placeholder="agent-tool-guardrail"
            hint="Lower-case letters, digits and single hyphens, starting with a letter. Callers use this id, and it cannot change." />
          {id !== '' && !idOk && <p class="field-error" role="alert">Use lower-case letters, digits and single hyphens, starting with a letter.</p>}
          {namespaces.length > 0 && (
            <SelectField label="Namespace" value={namespace} onChange={setNamespace}
              hint="The team or unit that owns the policy. It decides who may change it and what it must satisfy to be published, and it cannot change later."
              options={[...(canEverywhere('write') ? [{ value: '', label: 'No namespace' }] : []), ...namespaces.map(n => ({ value: n.id, label: n.description ? `${n.id}: ${n.description}` : n.id }))]} />
          )}
          {chosen?.constraints && <p class="section-note" role="note">{requires(chosen)}</p>}
        </section>
        {profile && (profile.authorMustSet ?? []).length > 0 && (
          <section class="card">
            <h2>3. Decide what this profile leaves to you</h2>
            {(profile.authorMustSet ?? []).map(f => (
              <JsonField key={profile.id + f.field} label={f.field} hint={f.hint} value={fields[f.field]} onChange={v => setFields({ ...fields, [f.field]: v })} />
            ))}
          </section>
        )}
        {error && <p class="field-error" role="alert">{error}</p>}
        <div class="row">
          <button type="submit" class="primary" disabled={!profile || !idOk || busy}>Create draft</button>
          <button type="button" onClick={() => props.go('/')}>Cancel</button>
        </div>
      </form>
    </main>
  );
}

// ---- test console ----------------------------------------------------

function sampleInput(schema: Doc | undefined): Record<string, unknown> {
  const out: Record<string, unknown> = {};
  const props = schema?.properties;
  if (typeof props !== 'object' || props === null) return out;
  for (const [name, p] of Object.entries<any>(props)) {
    if (Array.isArray(p?.enum) && p.enum.length) { out[name] = p.enum[0]; continue; }
    switch (p?.type) {
      case 'string': out[name] = ''; break;
      case 'number': case 'integer': out[name] = 0; break;
      case 'boolean': out[name] = false; break;
      case 'array': out[name] = []; break;
      case 'object': out[name] = sampleInput(p); break;
    }
  }
  return out;
}

// A rule that asked another policy is followed by that policy's own rules, indented.
function traceRows(nodes: TraceNode[], depth: number): ComponentChildren[] {
  return nodes.flatMap((n, i) => [
    <tr key={`${depth}-${i}`}>
      <td style={depth ? { paddingLeft: `${depth * 1.5 + 0.5}rem` } : undefined}><code>{n.rule}</code>{n.policy && <span class="sub">asked {n.policy}{n.version ? ` v${n.version}` : ''}</span>}{n.evaluator && <span class="sub">asked the {n.evaluatorType} {n.evaluator}</span>}</td>
      <td><span class={`status ${n.status.toLowerCase()}`}>{n.status}</span>{n.skipped ? ' (skipped)' : ''}</td>
      <td>{[n.error, n.scores ? `scores: ${Object.entries(n.scores).map(([label, score]) => `${label} ${score}`).join(', ')}` : '', n.defaultApplied ? `default of ${n.policy} applied` : '', n.onIndeterminateApplied ? `failure setting of ${n.policy} applied` : ''].filter(Boolean).join('; ')}</td>
    </tr>,
    ...traceRows(n.evaluated ?? [], depth + 1),
  ]);
}

function OutputView({ output }: { output: Output }) {
  const t = output.trace;
  return (
    <div class="output" aria-live="polite">
      <p class="result-line">
        <span class={`status ${output.status.toLowerCase()}`}>{output.status}</span>
        {output.status === 'FIRED' && <code class="outcome">{JSON.stringify(output.outcome)}</code>}
        {t.defaultApplied && <span class="chip">default applied</span>}
        {t.onIndeterminateApplied && <span class="chip invalid">failure setting applied</span>}
      </p>
      {output.reason && <p><strong>Reason:</strong> {output.reason}</p>}
      {t.indeterminate && <p><strong>Why it failed:</strong> {t.indeterminate.cause}{t.indeterminate.rule ? ` in rule ${t.indeterminate.rule}` : ''}{t.indeterminate.message ? `: ${t.indeterminate.message}` : ''}</p>}
      {(output.obligations ?? []).length > 0 && <p><strong>Obligations:</strong> <code>{JSON.stringify(output.obligations)}</code></p>}
      <table class="trace">
        <caption>Trace: rules in the order they were evaluated</caption>
        <thead><tr><th scope="col">Rule</th><th scope="col">Result</th><th scope="col">Detail</th></tr></thead>
        <tbody>
          {(t.evaluated ?? []).length === 0 && <tr><td colSpan={3}>No rule was evaluated.</td></tr>}
          {traceRows(t.evaluated ?? [], 0)}
        </tbody>
      </table>
      <details><summary>Full output (JSON)</summary><pre>{JSON.stringify(output, null, 2)}</pre></details>
    </div>
  );
}

function TestConsole({ id, doc }: { id: string; doc: Doc }) {
  const [ranInput, setRanInput] = useState<Record<string, unknown> | null>(null);
  const [saved, setSaved] = useState(0);
  const [input, setInput] = useState<unknown>(() => sampleInput(doc.inputSchema));
  const [output, setOutput] = useState<Output | null>(null);
  const [error, setError] = useState('');
  const [issues, setIssues] = useState<Issue[]>([]);
  const [busy, setBusy] = useState(false);
  const run = async () => {
    setBusy(true); setError(''); setIssues([]);
    try {
      if (typeof input !== 'object' || input === null || Array.isArray(input)) throw new Error('The input must be a JSON object.');
      setOutput(await api.testRun(doc, input as Record<string, unknown>));
      setRanInput(input as Record<string, unknown>);
    } catch (e) {
      setOutput(null);
      if (e instanceof ApiError && e.code === 'INVALID_POLICY') { setError('Fix the errors in the policy before testing it.'); setIssues(e.details?.issues ?? []); } else setError(message(e));
    } finally { setBusy(false); }
  };
  return (
    <section class="card">
      <h3>Try the policy</h3>
      <p class="section-note">Runs the policy as it is in the editor, saved or not, with the engine the runtime uses. Nothing is stored.</p>
      <JsonField label="Input" wide value={input} onChange={setInput} rows={8} />
      <div class="row">
        <button type="button" class="primary" onClick={run} disabled={busy}>{busy ? 'Running…' : 'Run'}</button>
        <button type="button" class="quiet" onClick={() => setInput(sampleInput(doc.inputSchema))}>Reset to an empty sample</button>
      </div>
      {error && <p class="field-error" role="alert">{error}</p>}
      <IssueList issues={issues} />
      {output && <OutputView output={output} />}
      {output && ranInput && can('write') && <SaveCase id={id} input={ranInput} output={output} done={() => setSaved(n => n + 1)} />}
      <SavedTests id={id} refresh={saved} />
    </section>
  );
}

// WhatIf replays the recorded decisions of a policy against what is in
// the editor, or against a published version, and lists the answers that
// would change (FR-5.5).
function WhatIf({ id, doc }: { id: string; doc: Doc }) {
  const [enabled, setEnabled] = useState(false);
  const [versions, setVersions] = useState<VersionSummary[]>([]);
  const [target, setTarget] = useState('editor');
  const [report, setReport] = useState<ReplayReport | null>(null);
  const [against, setAgainst] = useState('');
  const [error, setError] = useState('');
  const [issues, setIssues] = useState<Issue[]>([]);
  const [busy, setBusy] = useState(false);
  useEffect(() => {
    api.listDecisions({ policy: id, limit: 1 }).then(r => setEnabled(r.enabled)).catch(() => setEnabled(false));
    api.listVersions(id).then(setVersions).catch(() => setVersions([]));
  }, [id]);
  if (!enabled) return null;
  const run = async () => {
    setBusy(true); setError(''); setIssues([]); setReport(null);
    try {
      setReport(await api.replay(id, target === 'editor' ? { document: doc } : { version: Number(target) }));
      setAgainst(target === 'editor' ? 'what is in the editor' : `version ${target}`);
    } catch (e) {
      if (e instanceof ApiError && e.code === 'INVALID_POLICY') { setError('Fix the errors in the policy before replaying decisions against it.'); setIssues(e.details?.issues ?? []); } else setError(message(e));
    } finally { setBusy(false); }
  };
  const answer = (a: ReplayAnswer) => (
    <>
      <span class={`status ${a.status.toLowerCase()}`}>{a.status}</span>{' '}
      {a.outcome !== undefined && <code class="outcome">{JSON.stringify(a.outcome)}</code>}
      {a.version ? <span class="sub">version {a.version}</span> : null}
      {a.reason && <span class="sub">{a.reason}</span>}
    </>
  );
  const skipped = report ? report.skippedNoInput + report.skippedRedacted : 0;
  return (
    <section class="card">
      <h3>What if: replay recorded decisions</h3>
      <p class="section-note">Evaluates the policy against the inputs of the decisions the runtimes recorded, and lists the answers that would have been different from what callers received. Nothing is stored or changed.</p>
      <div class="row end">
        <div class="field">
          <label for="whatif-target">Replay against</label>
          <select id="whatif-target" value={target} onChange={e => setTarget((e.target as HTMLSelectElement).value)}>
            <option value="editor">What is in the editor now</option>
            {versions.map(v => <option key={v.version} value={String(v.version)}>Version {v.version}{v.mode !== 'enforce' ? ` (${v.mode})` : ''}</option>)}
          </select>
        </div>
        <button type="button" onClick={run} disabled={busy}>{busy ? 'Replaying…' : 'Replay recorded decisions'}</button>
      </div>
      {error && <p class="field-error" role="alert">{error}</p>}
      <IssueList issues={issues} />
      {report && (
        <div class="output" aria-live="polite">
          {report.replayed === 0
            ? <p role="status">{skipped > 0 ? 'None of the recorded decisions of this policy can be replayed.' : 'No decision of this policy has been recorded yet, so there is nothing to replay.'}</p>
            : (
              <p role="status">
                <strong>{report.changed === 0 ? 'No answer would change.' : `${report.changed} of ${report.replayed} ${report.replayed === 1 ? 'answer' : 'answers'} would change.`}</strong>{' '}
                Replayed {report.replayed} {report.replayed === 1 ? 'decision' : 'decisions'} made between {exactTime(report.oldest!)} and {exactTime(report.newest!)} against {against}.
              </p>
            )}
          {report.truncated && <p class="section-note">More decisions are recorded than one replay takes; these are the newest.</p>}
          {skipped > 0 && (
            <p class="section-note">
              {skipped} {skipped === 1 ? 'decision was' : 'decisions were'} left out:{' '}
              {[report.skippedNoInput > 0 ? `${report.skippedNoInput} without a recorded input` : '', report.skippedRedacted > 0 ? `${report.skippedRedacted} with redacted values` : ''].filter(Boolean).join(', ')}.
            </p>
          )}
          {report.transitions.length > 0 && (
            <ul class="transitions" aria-label="Changes by answer">
              {report.transitions.map(t => <li key={`${t.from}>${t.to}`}><strong>{t.count}</strong> from <code>{t.from}</code> to <code>{t.to}</code></li>)}
            </ul>
          )}
          {report.changes.length > 0 && (
            <div class="scroll-x">
              <table class="fleet">
                <caption>{report.changed > report.changes.length ? `The newest ${report.changes.length} of the ${report.changed} decisions that would change` : 'The decisions that would change, newest first'}</caption>
                <thead><tr><th scope="col">Decided</th><th scope="col">Input</th><th scope="col">Was answered</th><th scope="col">Would be answered</th></tr></thead>
                <tbody>
                  {report.changes.map(c => (
                    <tr key={c.decision}>
                      <td>{exactTime(c.time)}<span class="sub">{c.environment}</span></td>
                      <td><code class="wrap">{JSON.stringify(c.input)}</code></td>
                      <td>{answer(c.recorded)}</td>
                      <td>{answer(c.replayed)}</td>
                    </tr>
                  ))}
                </tbody>
              </table>
            </div>
          )}
        </div>
      )}
    </section>
  );
}

// SaveCase keeps the run that was just made as a saved test case: this
// input must keep giving this status and outcome.
function SaveCase(props: { id: string; input: Record<string, unknown>; output: Output; done: () => void }) {
  const [name, setName] = useState('');
  const [error, setError] = useState('');
  const save = async () => {
    setError('');
    try {
      const tests = await api.getTests(props.id);
      if (tests.some(t => t.name === name.trim())) throw new Error(`There is already a test case named ${name.trim()}.`);
      const expect: Record<string, unknown> = { status: props.output.status };
      if (props.output.outcome !== undefined) expect.outcome = props.output.outcome;
      await api.putTests(props.id, [...tests, { name: name.trim(), input: props.input, expect }]);
      setName(''); props.done();
    } catch (e) { setError(message(e)); }
  };
  return (
    <div class="grid">
      <TextField label="Keep this result as a test case" value={name} placeholder="what this case shows" onChange={setName}
        hint="Saved test cases run before every publish. A draft that fails one is not published." />
      <div class="row"><button type="button" onClick={save} disabled={!name.trim()}>Save test case</button></div>
      {error && <p class="field-error" role="alert">{error}</p>}
    </div>
  );
}

function SavedTests({ id, refresh }: { id: string; refresh: number }) {
  const [tests, setTests] = useState<TestCase[] | null>(null);
  const [report, setReport] = useState<TestReport | null>(null);
  const [error, setError] = useState('');
  useEffect(() => { setReport(null); api.getTests(id).then(setTests).catch(e => setError(message(e))); }, [id, refresh]);
  const run = () => { setError(''); api.runTests(id).then(setReport).catch(e => { setReport(null); setError(e instanceof ApiError && e.code === 'INVALID_POLICY' ? 'The saved draft has errors. Fix and save it, then run the test cases.' : message(e)); }); };
  const remove = (name: string) => { setError(''); api.putTests(id, (tests ?? []).filter(t => t.name !== name)).then(t => { setTests(t); setReport(null); }).catch(e => setError(message(e))); };
  const result = (name: string) => report?.results.find(r => r.name === name);
  return (
    <>
      <h4>Saved test cases</h4>
      {error && <p class="field-error" role="alert">{error}</p>}
      {tests && tests.length === 0 && <p class="empty">None yet. Run the policy above, then keep the result as a test case.</p>}
      {tests && tests.length > 0 && (
        <>
          <table class="trace">
            <caption>Run against the saved draft, not unsaved changes in the editor</caption>
            <thead><tr><th scope="col">Test case</th><th scope="col">Expects</th><th scope="col">Result</th><th scope="col"><span class="visually-hidden">Remove</span></th></tr></thead>
            <tbody>
              {tests.map(t => {
                const r = result(t.name);
                return (
                  <tr key={t.name}>
                    <td>{t.name}</td>
                    <td><code>{JSON.stringify(t.expect)}</code></td>
                    <td>{r ? (r.passed ? 'Passed' : <span class="field-error">Failed: {(r.failures ?? []).join('; ')}</span>) : 'Not run'}</td>
                    <td>{can('write') && <button type="button" class="quiet danger" onClick={() => remove(t.name)} aria-label={`Remove test case ${t.name}`}>Remove</button>}</td>
                  </tr>
                );
              })}
            </tbody>
          </table>
          <div class="row">
            <button type="button" onClick={run}>Run saved test cases</button>
            {report && <span role="status">{report.passed ? `All ${report.total} passed` : `${report.failed} of ${report.total} failed`}</span>}
          </div>
        </>
      )}
    </>
  );
}

// ---- reviews ---------------------------------------------------------

// Reviews lists the requests to publish or promote: of one policy with
// their outcome, or everything that waits when no policy is given.
function Reviews(props: { policy?: string; refresh?: number; changed?: () => void; go?: (to: string) => void }) {
  const [list, setList] = useState<Review[] | null>(null);
  const [required, setRequired] = useState(false);
  const [error, setError] = useState('');
  const [done, setDone] = useState(0);
  useEffect(() => {
    api.listReviews(props.policy, props.policy ? undefined : 'pending').then(r => { setList(r.reviews); setRequired(r.required); }).catch(e => setError(message(e)));
  }, [props.policy, props.refresh, done]);
  const after = (p: Promise<unknown>) => { setError(''); p.then(() => { setDone(n => n + 1); props.changed?.(); }).catch(e => setError(message(e))); };
  const asks = (r: Review) => (r.kind === 'promote' ? `Promote version ${r.version} to ${r.environment}` : (r.status === 'approved' ? `Publish draft revision ${r.revision} (version ${r.version})` : `Publish draft revision ${r.revision}`));
  const state = (r: Review) => {
    switch (r.status) {
      case 'pending': return 'Waiting for a second person';
      case 'approved': return `Approved by ${r.decidedBy}`;
      case 'rejected': return `Rejected by ${r.decidedBy}: ${r.reason}`;
      case 'withdrawn': return `Withdrawn by ${r.decidedBy}`;
      default: return `Lapsed: ${r.reason}`;
    }
  };
  const reject = (r: Review) => {
    const reason = prompt(`Why is review ${r.id} rejected? The requester sees this.`);
    if (reason && reason.trim()) after(api.rejectReview(r.id, reason.trim()));
  };
  if (props.policy && !required && (list ?? []).length === 0) return null;
  const table = list && list.length > 0 && (
    <table class="trace">
      <thead><tr><th scope="col">Review</th>{!props.policy && <th scope="col">Policy</th>}<th scope="col">Asks to</th><th scope="col">Asked by</th><th scope="col">State</th><th scope="col"><span class="visually-hidden">Actions</span></th></tr></thead>
      <tbody>
        {list.map(r => (
          <tr key={r.id}>
            <td>{r.id}</td>
            {!props.policy && <td><a href={`/policies/${r.policy}`} onClick={e => { e.preventDefault(); props.go?.(`/policies/${r.policy}`); }}>{r.policy}</a></td>}
            <td>{asks(r)}{r.agentEnforcement && <span class="sub"><span class="chip invalid">lets an agent enforce</span> Approving makes the answer of an agent binding for callers.</span>}{r.comment && <span class="sub">{r.comment}</span>}</td>
            <td>{r.requestedBy}<span class="sub">{when(r.requestedAt)}</span></td>
            <td>{state(r)}</td>
            <td>{r.status === 'pending' && <>
              {canIn('review', r.namespace ?? '') && <button type="button" class="quiet" onClick={() => { if (confirm(`Approve review ${r.id}? This will ${asks(r).toLowerCase()} of ${r.policy} now.`)) after(api.approveReview(r.id)); }} aria-label={`Approve review ${r.id}`}>Approve</button>}
              {canIn('review', r.namespace ?? '') && <button type="button" class="quiet danger" onClick={() => reject(r)} aria-label={`Reject review ${r.id}`}>Reject</button>}
              {canIn('publish', r.namespace ?? '') && <button type="button" class="quiet" onClick={() => after(api.withdrawReview(r.id))} aria-label={`Withdraw review ${r.id}`}>Withdraw</button>}
            </>}</td>
          </tr>
        ))}
      </tbody>
    </table>
  );
  if (props.policy) {
    return (
      <>
        <h3>Reviews</h3>
        <p class="section-note">A publish or a promotion of this policy waits for the approval of a second person. Whoever asked for a change, or wrote the draft, cannot approve it.</p>
        {error && <p class="field-error" role="alert">{error}</p>}
        {list && list.length === 0 && <p class="empty">No review yet.</p>}
        {table}
      </>
    );
  }
  return (
    <main class="content">
      <h1>Reviews</h1>
      <p class="section-note">The publishes and promotions that wait for the approval of a second person. Whoever asked for a change, or wrote the draft, cannot approve it.</p>
      {error && <p class="field-error" role="alert">{error}</p>}
      <section class="card">
        {!list && !error && <p class="empty">Loading…</p>}
        {list && list.length === 0 && <p class="empty">{required ? 'Nothing is waiting for review.' : 'This Studio does not require review, so nothing waits here.'}</p>}
        {table}
      </section>
    </main>
  );
}

// ---- history ---------------------------------------------------------

function History({ id, refresh, draftRevision, restored, reviewed, environments }: { id: string; refresh: number; draftRevision?: number; restored: (version: number) => void; reviewed: () => void; environments: Environment[] }) {
  const [versions, setVersions] = useState<VersionSummary[] | null>(null);
  const [deployed, setDeployed] = useState<Record<string, number>>({});
  const [answering, setAnswering] = useState<Record<string, number>>({});
  const [promoted, setPromoted] = useState(0);
  const [notice, setNotice] = useState('');
  const [open, setOpen] = useState<Version | null>(null);
  const [changes, setChanges] = useState<{ title: string; list: Change[] } | null>(null);
  const [audit, setAudit] = useState<AuditEntry[] | null>(null);
  const [error, setError] = useState('');
  useEffect(() => {
    setOpen(null); setChanges(null);
    api.listVersions(id).then(setVersions).catch(e => setError(message(e)));
    api.getPolicy(id).then(p => {
      setDeployed(Object.fromEntries((p.deployed ?? []).map(d => [d.environment, d.version])));
      setAnswering(Object.fromEntries((p.deployed ?? []).filter(d => d.answering).map(d => [d.environment, d.answering as number])));
    }).catch(e => setError(message(e)));
    if (can('audit')) api.listAudit(id).then(setAudit).catch(e => setError(message(e)));
  }, [id, refresh, draftRevision, promoted]);
  const names = environments.map(e => e.name);
  // Where a version is active, and where it can go next: the environment
  // after one it is active in, unless it is active there already.
  const activeIn = (v: number) => names.filter(n => deployed[n] === v);
  const nextFor = (v: number) => names.filter((n, i) => i > 0 && deployed[names[i - 1]] === v && deployed[n] !== v);
  const promote = (v: number, to: string) => {
    const now = deployed[to];
    const shadow = versions?.find(x => x.version === v)?.mode === 'shadow';
    const effect = shadow ? ' It is in shadow mode: it will be evaluated and logged there, and the version that answers callers stays.' : (now ? ` It replaces version ${now} there.` : '');
    if (!confirm(`Make version ${v} of ${id} active in ${to}?${effect} Runtimes of ${to} pick it up at their next poll.`)) return;
    setError(''); setNotice('');
    api.promote(id, v, to).then(async r => {
      setPromoted(n => n + 1);
      if (isReview(r)) { setNotice(`Review ${r.id} asks to promote version ${v} to ${to}. It happens when a second person approves it.`); return; }
      setNotice(`Version ${v} is active in ${to}.${await staged(to)}`);
    }).catch(e => setError(message(e)));
  };
  const inMode = (m: unknown) => (m === 'shadow' || m === 'advisory' ? ` in ${m} mode` : '');
  // Where a shadow version is active, the version that still answers.
  const place = (v: number, n: string) => (answering[n] && deployed[n] === v ? `${n} (logged only, v${answering[n]} answers)` : n);
  const answersIn = (v: number) => names.filter(n => answering[n] === v);
  const did = (e: AuditEntry) => {
    const d = e.details ?? {};
    switch (e.action) {
      case 'policy.create': return 'Created the policy';
      case 'draft.save': return `Saved draft revision ${d.revision}`;
      case 'draft.discard': return `Discarded draft revision ${d.revision}`;
      case 'policy.publish': return `Published version ${d.version}${inMode(d.mode)}${d.rolloutShare ? `, for ${d.rolloutShare} percent of the runtimes at first` : ''}`;
      case 'policy.promote': return `Made version ${d.version} active in ${d.environment}${inMode(d.mode)}${d.rolloutShare ? `, for ${d.rolloutShare} percent of its runtimes at first` : ''}`;
      case 'policy.rollback': return `Restored version ${d.fromVersion} as the draft`;
      case 'review.request': return `Asked for review ${d.review}: ${d.kind === 'promote' ? `promote version ${d.version} to ${d.environment}` : `publish draft revision ${d.revision}`}`;
      case 'review.approve': return `Approved review ${d.review}, asked for by ${d.requestedBy}`;
      case 'review.reject': return `Rejected review ${d.review}: ${d.reason}`;
      case 'review.withdraw': return `Withdrew review ${d.review}`;
      case 'review.outdated': return `Review ${d.review} lapsed: ${d.reason}`;
      case 'tests.replace': return `Saved ${d.testCases} test ${d.testCases === 1 ? 'case' : 'cases'}`;
      default: return e.action;
    }
  };
  const latest = versions?.[0]?.version;
  // Compare a version with what is current: the draft when one is stored, else the latest version.
  const compare = (v: number) => {
    const to = draftRevision !== undefined ? 'draft' : String(latest);
    setError('');
    api.diff(id, String(v), to).then(list => setChanges({ title: `Changes from version ${v} to ${to === 'draft' ? 'the draft' : `version ${to}`}`, list })).catch(e => setError(message(e)));
  };
  const restore = (v: number) => {
    if (draftRevision !== undefined && !confirm(`Replace the current draft of ${id} with version ${v}?`)) return;
    setError('');
    api.rollback(id, v, draftRevision).then(() => restored(v)).catch(e => setError(message(e)));
  };
  const show = (x: unknown) => (x === undefined ? '' : JSON.stringify(x));
  return (
    <section class="card">
      <h3>Published versions</h3>
      <p class="section-note">A published version never changes. Publishing a draft adds the next one{names.length > 1 ? ` and makes it active in ${names[0]}. The other environments (${names.slice(1).join(', ')}) keep their version until one is promoted to them, in that order` : ''}.</p>
      {error && <p class="field-error" role="alert">{error}</p>}
      {notice && <p class="notice" role="status">{notice}</p>}
      {versions && versions.length === 0 && <p class="empty">Not published yet.</p>}
      {versions && versions.length > 0 && (
        <table class="trace">
          <thead><tr><th scope="col">Version</th><th scope="col">Mode</th><th scope="col">Published</th>{names.length > 1 ? <th scope="col">Active in</th> : <th scope="col">Bundle</th>}<th scope="col"><span class="visually-hidden">Actions</span></th></tr></thead>
          <tbody>
            {versions.map(v => (
              <tr key={v.version}>
                <td>v{v.version}</td>
                <td>{v.mode === 'enforce' ? 'enforce' : <span class="chip mode">{v.mode}</span>}
                  {names.length === 1 && activeIn(v.version).length > 0 && answering[names[0]] && <span class="sub">logged only, v{answering[names[0]]} answers</span>}
                  {names.length === 1 && answersIn(v.version).length > 0 && <span class="sub">answers callers</span>}</td>
                <td>{when(v.publishedAt)}</td>
                {names.length > 1 ? <td>{[...activeIn(v.version).map(n => place(v.version, n)), ...answersIn(v.version).map(n => `${n} (answers)`)].join(', ') || '—'}</td> : <td><code title={v.bundle}>{shortHash(v.bundle)}</code></td>}
                <td><button type="button" class="quiet" aria-expanded={open?.version === v.version}
                  onClick={() => (open?.version === v.version ? setOpen(null) : api.getVersion(id, v.version).then(setOpen).catch(e => setError(message(e))))}>
                  {open?.version === v.version ? 'Hide' : 'View'}</button>
                  {(draftRevision !== undefined || v.version !== latest) && <button type="button" class="quiet" onClick={() => compare(v.version)} aria-label={`Compare version ${v.version} with the current policy`}>Compare</button>}
                  {can('publish') && nextFor(v.version).map(to => <button key={to} type="button" class="quiet" onClick={() => promote(v.version, to)} aria-label={`Promote version ${v.version} to ${to}`}>Promote to {to}</button>)}
                  {v.version !== latest && can('write') && <button type="button" class="quiet" onClick={() => restore(v.version)} aria-label={`Restore version ${v.version} as the draft`}>Restore as draft</button>}</td>
              </tr>
            ))}
          </tbody>
        </table>
      )}
      {changes && (
        <>
          <h4>{changes.title}</h4>
          {changes.list.length === 0 ? <p class="empty">No differences.</p> : (
            <table class="trace">
              <thead><tr><th scope="col">Where</th><th scope="col">Change</th><th scope="col">Before</th><th scope="col">After</th></tr></thead>
              <tbody>{changes.list.map(c => <tr key={c.path + c.op}><td><code>{c.path}</code></td><td>{c.op}</td><td><code>{show(c.from)}</code></td><td><code>{show(c.to)}</code></td></tr>)}</tbody>
            </table>
          )}
        </>
      )}
      {open && <><h4>Version {open.version}</h4><pre>{JSON.stringify(open.document, null, 2)}</pre></>}
      <Reviews policy={id} refresh={refresh + promoted + (draftRevision ?? 0)} changed={() => { setPromoted(n => n + 1); reviewed(); }} />
      {can('audit') && <>
      <h4>Activity</h4>
      <p class="section-note">Every change to this policy: who, what and when. Entries cannot be edited or removed.</p>
      {audit && audit.length === 0 && <p class="empty">No changes recorded.</p>}
      {audit && audit.length > 0 && (
        <table class="trace">
          <thead><tr><th scope="col">When</th><th scope="col">Who</th><th scope="col">What</th></tr></thead>
          <tbody>{audit.map(e => <tr key={e.seq}><td>{when(e.time)}</td><td>{e.actor}</td><td>{did(e)}</td></tr>)}</tbody>
        </table>
      )}
      </>}
    </section>
  );
}

// ---- editor ----------------------------------------------------------

type Tab = 'form' | 'raw' | 'test' | 'history' | 'analytics';
const TABS: { id: Tab; label: string }[] = [{ id: 'form', label: 'Edit' }, { id: 'raw', label: 'Raw JSON' }, { id: 'test', label: 'Test' }, { id: 'history', label: 'History' }, { id: 'analytics', label: 'Analytics' }];

function Editor(props: { id: string; go: (to: string) => void; changed: () => void; environments: Environment[] }) {
  const { id } = props;
  const [draft, setDraft] = useState<Draft | null>(null);
  const [doc, setDoc] = useState<Doc>({});
  const [dirty, setDirty] = useState(false);
  const [validation, setValidation] = useState<Validation | null>(null);
  const [tab, setTab] = useState<Tab>('form');
  const [busy, setBusy] = useState('');
  const [error, setError] = useState('');
  const [notice, setNotice] = useState('');
  const [history, setHistory] = useState(0);
  const seq = useRef(0);

  const load = useCallback(async () => {
    setError('');
    try {
      const d = await api.getDraft(id);
      setCurrentNamespace(typeof d.document.namespace === 'string' ? d.document.namespace : '');
      setDraft(d); setDoc(d.document); setValidation(d.validation); setDirty(false);
    } catch (e) {
      setDraft(null);
      setError(e instanceof ApiError && e.code === 'NOT_FOUND' ? `There is no policy named ${id}.` : message(e));
    }
  }, [id]);
  useEffect(() => { setCurrentNamespace(undefined); setDraft(null); setNotice(''); setTab('form'); load(); return () => setCurrentNamespace(undefined); }, [load]);

  // Live validation, shortly after the last change.
  useEffect(() => {
    if (!dirty) return;
    const mine = ++seq.current;
    const t = setTimeout(() => {
      api.validate(doc).then(v => { if (mine === seq.current) setValidation(v); }).catch(() => { /* the next change retries */ });
    }, 300);
    return () => clearTimeout(t);
  }, [doc, dirty]);

  // Leaving with unsaved changes asks first.
  useEffect(() => {
    if (!dirty) return;
    const on = (e: BeforeUnloadEvent) => { e.preventDefault(); };
    addEventListener('beforeunload', on);
    return () => removeEventListener('beforeunload', on);
  }, [dirty]);

  const update = useCallback((change: (d: Doc) => void) => {
    setDoc(prev => { const next = structuredClone(prev); change(next); return next; });
    setDirty(true); setNotice('');
  }, []);

  if (!draft) return <main class="content">{error ? <p class="field-error" role="alert">{error}</p> : <p class="empty">Loading…</p>}</main>;

  const stored = draft.revision > 0;
  const issues = validation?.issues ?? [];
  const errors = issues.filter(i => i.severity === 'error').length;
  const warnings = issues.filter(i => i.severity === 'warning');
  const act = async (label: string, fn: () => Promise<void>) => {
    setBusy(label); setError(''); setNotice('');
    try { await fn(); } catch (e) {
      if (e instanceof ApiError && e.code === 'CONFLICT') setError('Someone else changed this draft since you opened it. Copy what you need from the raw view, then reload to see their version.');
      else if (e instanceof ApiError && e.code === 'INVALID_POLICY') { setError('The draft has errors and was not published. Nothing changed.'); if (e.details?.issues) setValidation({ valid: false, issues: e.details.issues }); } else if (e instanceof ApiError && e.code === 'TESTS_FAILED') setError(`Not published, and nothing changed: ${e.message}. Open the Test tab to see the saved test cases.`); else setError(message(e));
    } finally { setBusy(''); }
  };
  const save = async (): Promise<Draft> => {
    const d = await api.saveDraft(id, doc, draft.revision);
    setDraft(d); setValidation(d.validation); setDirty(false); props.changed();
    return d;
  };
  const publish = () => act('publish', async () => {
    // What the analysis found is put in front of the publisher once more.
    if (warnings.length > 0 && !confirm(`Publish with ${warnings.length === 1 ? 'this warning' : `these ${warnings.length} warnings`}?\n\n${warnings.slice(0, 5).map(w => `• ${w.message}`).join('\n')}${warnings.length > 5 ? `\n… and ${warnings.length - 5} more` : ''}`)) return;
    const d = dirty || !stored ? await save() : draft;
    const v = await api.publish(id, d.revision);
    if (isReview(v)) {
      await load(); setHistory(h => h + 1);
      setNotice(`Review ${v.id} asks to publish this draft. It is published when a second person approves it; changing the draft takes the request back.`);
      return;
    }
    await load(); setHistory(h => h + 1); props.changed();
    const envs = props.environments;
    const steps = await staged(envs[0]?.name ?? '');
    setNotice(envs.length > 1
      ? `Published version ${v.version}. It is active in ${envs[0].name}; promote it from the History tab to reach ${envs[1].name}.${steps}`
      : steps ? `Published version ${v.version}.${steps}` : `Published version ${v.version}. Runtimes pick up bundle ${shortHash(v.bundle)} at their next poll.`);
  });
  const discard = () => act('discard', async () => {
    if (!confirm(draft.basedOnVersion ? `Discard the draft of ${id}? Version ${draft.basedOnVersion} stays published.` : `Discard ${id}? It was never published, so the policy is removed.`)) return;
    if (stored) await api.deleteDraft(id);
    props.changed();
    if (draft.basedOnVersion) await load(); else props.go('/');
  });

  const state = stored
    ? `Draft, revision ${draft.revision}${draft.basedOnVersion ? `, based on version ${draft.basedOnVersion}` : ', never published'}`
    : `Published version ${draft.basedOnVersion}, no draft`;

  return (
    <main class="content">
      <header class="editor-head">
        <div>
          <h1>{id}</h1>
          <p class="state">{state}{dirty ? ' · unsaved changes' : ''}{draft.updatedAt ? ` · saved ${when(draft.updatedAt)}` : ''}</p>
        </div>
        <div class="row">
          {can('write') && <button type="button" onClick={() => act('save', async () => { await save(); setNotice('Draft saved.'); })} disabled={!dirty || !!busy}>{busy === 'save' ? 'Saving…' : 'Save draft'}</button>}
          {can('publish') && <button type="button" class="primary" onClick={publish} disabled={!!busy || errors > 0 || (!stored && !dirty) || (dirty && !can('write'))}
            title={errors > 0 ? 'Fix the errors first' : (!stored && !dirty ? 'There are no changes to publish' : (dirty && !can('write') ? 'Your role publishes what is saved. Undo your changes first.' : ''))}>{busy === 'publish' ? 'Publishing…' : (dirty && can('write') ? 'Save and publish' : 'Publish')}</button>}
          {((stored && can('write')) || dirty) && <button type="button" class="quiet danger" onClick={stored && can('write') ? discard : () => load()} disabled={!!busy}>{stored && can('write') ? 'Discard draft' : 'Undo changes'}</button>}
        </div>
      </header>
      {!can('write') && <p class="section-note" role="note">{can('publish') ? 'Your role publishes drafts and cannot change them. Changes you make here cannot be saved.' : 'You can read this policy. Your role does not let you change it; changes you make here cannot be saved.'}</p>}
      <div aria-live="polite">
        {notice && <p class="notice">{notice}</p>}
        {error && <p class="field-error" role="alert">{error}</p>}
      </div>
      <p class={errors ? 'validity bad' : 'validity good'} role="status">
        {validation === null ? 'Checking…' : errors ? `${errors} ${errors === 1 ? 'error' : 'errors'} to fix before publishing` : (warnings.length ? `Valid, with ${warnings.length} ${warnings.length === 1 ? 'warning' : 'warnings'} to review before publishing` : 'Valid')}
      </p>
      <div class="tabs" role="tablist" aria-label="Policy views">
        {TABS.filter(t => t.id !== 'analytics' || can('audit')).map(t => (
          <button key={t.id} type="button" role="tab" id={`tab-${t.id}`} aria-selected={tab === t.id} aria-controls="tabpanel" class={tab === t.id ? 'tab selected' : 'tab'} onClick={() => setTab(t.id)}>{t.label}</button>
        ))}
      </div>
      <div id="tabpanel" role="tabpanel" aria-labelledby={`tab-${tab}`}>
        {tab === 'form' && (
          <>
            {errors === 0 && warnings.length > 0 && (
              <section class="card review">
                <h3>To review before publishing</h3>
                <p class="section-note">The policy is valid. These findings point at rules that may not do what was meant; each is also shown at the rule it is about.</p>
                <IssueList issues={warnings} />
              </section>
            )}
            {issues.filter(i => !/^\/(inputSchema|outcomeType|body|default|onIndeterminate)(\/|$)/.test(i.path)).length > 0 && (
              <section class="card"><h3>To fix</h3><IssueList issues={issues.filter(i => !/^\/(inputSchema|outcomeType|body|default|onIndeterminate)(\/|$)/.test(i.path))} /></section>
            )}
            <PolicyForm doc={doc} update={update} issues={issues} />
          </>
        )}
        {tab === 'raw' && (
          <section class="card">
            <h3>Policy document</h3>
            <p class="section-note">The same document the form edits. Changes here show in the form and the other way round.</p>
            <JsonField label="Document (JSON)" wide value={doc} rows={28}
              onChange={v => { if (typeof v === 'object' && v !== null && !Array.isArray(v)) { setDoc(v as Doc); setDirty(true); setNotice(''); } }} />
            <IssueList issues={issues} />
          </section>
        )}
        {tab === 'test' && <TestConsole id={id} doc={doc} />}
        {tab === 'test' && can('audit') && <WhatIf id={id} doc={doc} />}
        {tab === 'analytics' && can('audit') && <AnalyticsView id={id} go={props.go} />}
        {tab === 'history' && <History id={id} refresh={history} environments={props.environments} draftRevision={stored ? draft.revision : undefined}
          reviewed={() => { load(); props.changed(); }}
          restored={v => { load().then(() => { props.changed(); setTab('form'); setNotice(`Version ${v} is now the draft. Publish it to go back to it; the saved test cases run first.`); }); }} />}
      </div>
    </main>
  );
}

// ---- fleet (FR-2.12) -------------------------------------------------

const runtimeState: Record<Runtime['status'], { label: string; chip: string; means: string }> = {
  healthy: { label: 'Up to date', chip: 'chip good', means: 'asked lately and runs the current bundle' },
  behind: { label: 'Behind', chip: 'chip draft', means: 'runs another bundle than the current one' },
  failing: { label: 'Sync failing', chip: 'chip invalid', means: 'its last attempt to get the bundle failed' },
  silent: { label: 'Not responding', chip: 'chip invalid', means: 'has not asked for a bundle for three of its poll intervals' },
};

function ago(iso: string, now: number): string {
  const s = Math.max(0, Math.round((now - new Date(iso).getTime()) / 1000));
  if (s < 5) return 'just now';
  if (s < 90) return `${s} seconds ago`;
  if (s < 5400) return `${Math.round(s / 60)} minutes ago`;
  if (s < 129600) return `${Math.round(s / 3600)} hours ago`;
  return when(iso);
}

// AnalyticsView is the feedback analytics of a policy (FR-5.6): what its
// rules did in the decisions the runtimes recorded, where a shadow version
// disagreed, and what people overrode. It is a report: nothing here
// changes the policy.
const PERIODS: { id: string; label: string; hours: number }[] = [
  { id: 'all', label: 'All stored decisions', hours: 0 }, { id: 'day', label: 'The last 24 hours', hours: 24 },
  { id: 'week', label: 'The last 7 days', hours: 168 }, { id: 'month', label: 'The last 30 days', hours: 720 },
];
function AnalyticsView({ id, go }: { id: string; go: (to: string) => void }) {
  const [versions, setVersions] = useState<VersionSummary[]>([]);
  const [version, setVersion] = useState('');
  const [period, setPeriod] = useState('all');
  const [report, setReport] = useState<Analytics | null>(null);
  const [error, setError] = useState('');
  const [off, setOff] = useState(false);
  useEffect(() => { api.listVersions(id).then(setVersions).catch(() => setVersions([])); }, [id]);
  useEffect(() => {
    let live = true;
    setError('');
    const hours = PERIODS.find(p => p.id === period)?.hours ?? 0;
    api.analytics(id, { version: version ? Number(version) : undefined, from: hours ? new Date(Date.now() - hours * 3600e3).toISOString() : undefined })
      .then(r => { if (live) { setReport(r); setOff(false); } })
      .catch(e => { if (!live) return; setReport(null); if (e instanceof ApiError && e.code === 'ENDPOINT_DISABLED') setOff(true); else setError(message(e)); });
    return () => { live = false; };
  }, [id, version, period]);
  const n = (count: number, one: string, many: string) => `${count} ${count === 1 ? one : many}`;
  const share = (count: number) => (report && report.decisions > 0 ? `${Math.round((count / report.decisions) * 100)}%` : '');
  return (
    <section class="card">
      <h3>What the rules did</h3>
      <p class="section-note">Counted from the decisions the runtimes recorded. This is a report: it changes nothing. To act on it, edit the policy and publish it as any other change.</p>
      {off ? (
        <p class="empty" role="status">Studio does not keep decisions. To see analytics, set <code>studio.decisions.enabled</code> on Studio and <code>verdict.decisionLog.ship.enabled</code> on the runtimes.</p>
      ) : (
        <>
          <div class="row end">
            <div class="field">
              <label for="analytics-period">Period</label>
              <select id="analytics-period" value={period} onChange={e => setPeriod((e.target as HTMLSelectElement).value)}>
                {PERIODS.map(p => <option key={p.id} value={p.id}>{p.label}</option>)}
              </select>
            </div>
            <div class="field">
              <label for="analytics-version">Decisions of</label>
              <select id="analytics-version" value={version} onChange={e => setVersion((e.target as HTMLSelectElement).value)}>
                <option value="">Every version</option>
                {versions.map(v => <option key={v.version} value={String(v.version)}>Version {v.version}{v.mode !== 'enforce' ? ` (${v.mode})` : ''}</option>)}
              </select>
            </div>
          </div>
          {error && <p class="field-error" role="alert">{error}</p>}
          {report && (
            <div aria-live="polite">
              {report.decisions === 0 ? (
                <p class="empty" role="status">No decision of this policy is recorded for this period.</p>
              ) : (
                <>
                  <p role="status">
                    <strong>{n(report.decisions, 'decision', 'decisions')}</strong> between {exactTime(report.oldest!)} and {exactTime(report.newest!)}:{' '}
                    {[
                      `${report.byRules} answered by a rule`,
                      report.byDefault > 0 ? `${report.byDefault} by the default` : '',
                      report.byOnIndeterminate > 0 ? `${report.byOnIndeterminate} by the answer for rules that cannot be evaluated` : '',
                      report.unanswered > 0 ? `${report.unanswered} without an answer` : '',
                    ].filter(Boolean).join(', ')}.
                  </p>
                  {report.truncated && <p class="section-note">More decisions are recorded than one report reads; these are the newest.</p>}
                  {report.versions.length > 1 && <p class="section-note">{report.versions.map(v => `Version ${v.version} made ${v.decisions}`).join(', ')}. A rule that was added in a later version has had less time to decide.</p>}
                  {report.unattributed > 0 && <p class="section-note">{n(report.unattributed, 'decision was', 'decisions were')} recorded by a runtime that does not say which rule gave the answer when several fired. They are not counted for any rule.</p>}
                </>
              )}
              {report.rules.length > 0 && (
                <div class="scroll-x">
                  <table class="fleet analytics">
                    <caption>Rules of version {report.rulesOf}, in the order of the policy</caption>
                    <thead><tr><th scope="col">Rule</th><th scope="col">Decided</th><th scope="col">Fired</th><th scope="col">Overruled</th><th scope="col">Could not be evaluated</th><th scope="col">Overridden by a person</th></tr></thead>
                    <tbody>
                      {report.rules.map(r => (
                        <tr key={r.rule}>
                          <th scope="row"><code>{r.rule}</code>{!r.inVersion && <span class="sub">not in version {report.rulesOf}</span>}{r.inVersion && r.decided === 0 && <span class="sub">never decided</span>}</th>
                          <td>{r.decided}{r.decided > 0 && <span class="sub">{share(r.decided)} of the decisions</span>}</td>
                          <td>{r.fired}</td>
                          <td>{r.overruled}</td>
                          <td>{r.indeterminate}</td>
                          <td>{r.overridden}</td>
                        </tr>
                      ))}
                    </tbody>
                  </table>
                </div>
              )}
              {report.decisions > 0 && report.neverDecided.length > 0 && (
                <p class="aside">{n(report.neverDecided.length, 'rule', 'rules')} never decided in these decisions: {report.neverDecided.map((r, i) => <>{i > 0 && ', '}<code>{r}</code></>)}. A rule that never decides may be unreachable, superseded by a rule before it, or waiting for a case that has not come up.</p>
              )}
              <h3>Shadow versions</h3>
              {report.shadow.decisions === 0 ? <p class="empty">No shadow version of this policy recorded a decision in this period.</p> : (
                <>
                  <p>{report.shadow.versions.map(v => `Version ${v.version} said something else than the caller got in ${v.differs ?? 0} of ${n(v.decisions, 'decision', 'decisions')}`).join('. ')}.</p>
                  {report.shadow.transitions.length > 0 && (
                    <ul class="transitions" aria-label="Disagreements by answer">
                      {report.shadow.transitions.map(t => <li key={`${t.from}>${t.to}`}><strong>{t.count}</strong> answered <code>{t.from}</code>, the shadow version said <code>{t.to}</code></li>)}
                    </ul>
                  )}
                </>
              )}
              <h3>Overridden by a person</h3>
              {report.overrides.count === 0 ? <p class="empty">No decision of this period is recorded as overridden. An override is recorded on a decision, on the Decisions page.</p> : (
                <div class="scroll-x">
                  <table class="fleet">
                    <caption>{report.overrides.count > report.overrides.recent.length ? `The newest ${report.overrides.recent.length} of ${report.overrides.count} overridden decisions` : `${n(report.overrides.count, 'overridden decision', 'overridden decisions')}, newest first`}</caption>
                    <thead><tr><th scope="col">Decided</th><th scope="col">The policy said</th><th scope="col">Decided by</th><th scope="col">The person decided</th><th scope="col">Why</th></tr></thead>
                    <tbody>
                      {report.overrides.recent.map(o => (
                        <tr key={o.decision}>
                          <td>{exactTime(o.decisionTime)}<span class="sub">version {o.version}, {o.environment}</span></td>
                          <td><span class={`status ${o.recorded.status.toLowerCase()}`}>{o.recorded.status}</span> {o.recorded.outcome !== undefined && <code class="outcome">{JSON.stringify(o.recorded.outcome)}</code>}</td>
                          <td>{o.decidedBy.length > 0 ? o.decidedBy.map((r, i) => <>{i > 0 && ', '}<code>{r}</code></>) : <span class="sub">no rule</span>}</td>
                          <td>{o.outcome !== undefined ? <code class="outcome">{JSON.stringify(o.outcome)}</code> : <span class="sub">not recorded</span>}</td>
                          <td>{o.reason}<span class="sub">recorded by {o.actor}{o.person ? ` for ${o.person}` : ''}, {exactTime(o.time)}</span></td>
                        </tr>
                      ))}
                    </tbody>
                  </table>
                </div>
              )}
              <p class="section-note"><a href="/decisions" onClick={e => { e.preventDefault(); go('/decisions'); }}>Open the decisions</a> to read single decisions or to record an override.</p>
            </div>
          )}
        </>
      )}
    </section>
  );
}

// OverrideForm shows and records that a person decided otherwise than a
// stored decision says (FR-5.6). It changes neither the decision nor the
// policy.
function OverrideForm({ decision, changed }: { decision: StoredDecision; changed: (o: Override | undefined) => void }) {
  const current = decision.override;
  const [editing, setEditing] = useState(false);
  const [outcome, setOutcome] = useState('');
  const [reason, setReason] = useState('');
  const [error, setError] = useState('');
  const [busy, setBusy] = useState(false);
  useEffect(() => { setEditing(false); setError(''); setOutcome(current?.outcome !== undefined ? JSON.stringify(current.outcome) : ''); setReason(current?.reason ?? ''); }, [decision.id, current]);
  const save = async (e: Event) => {
    e.preventDefault();
    if (!reason.trim()) { setError('Say why the person decided otherwise.'); return; }
    let value: unknown;
    const text = outcome.trim();
    // An outcome is JSON; a bare word such as ALLOW is taken as text.
    if (text) { try { value = JSON.parse(text); } catch { value = text; } }
    setBusy(true); setError('');
    try { changed(await api.putOverride(decision.id, value === undefined ? { reason } : { reason, outcome: value })); } catch (err) { setError(message(err)); } finally { setBusy(false); }
  };
  const remove = async () => {
    setBusy(true); setError('');
    try { await api.deleteOverride(decision.id); changed(undefined); } catch (err) { setError(message(err)); } finally { setBusy(false); }
  };
  return (
    <>
      <h3>Overridden by a person</h3>
      {current && !editing ? (
        <>
          <p class="aside">
            A person decided otherwise{current.outcome !== undefined ? <>: <code class="outcome">{JSON.stringify(current.outcome)}</code></> : ''}. {current.reason}
            <span class="sub">Recorded by {current.actor}{current.person ? ` for ${current.person}` : ''}, {exactTime(current.time)}</span>
          </p>
          <div class="row">
            <button type="button" class="quiet" onClick={() => setEditing(true)} disabled={busy}>Change the record</button>
            <button type="button" class="quiet" onClick={remove} disabled={busy}>Remove the record</button>
          </div>
        </>
      ) : !editing ? (
        <>
          <p class="section-note">If a person decided otherwise than the policy did, record it here. The record is counted in the analytics of the policy; it changes neither this decision nor the policy.</p>
          <button type="button" onClick={() => setEditing(true)}>Record an override</button>
        </>
      ) : (
        <form onSubmit={save} novalidate>
          <div class="field">
            <label for="override-outcome">What the person decided (optional)</label>
            <input id="override-outcome" type="text" value={outcome} onInput={e => setOutcome((e.target as HTMLInputElement).value)} />
            <span class="hint">An outcome of the policy, such as ALLOW, or any JSON value.</span>
          </div>
          <div class="field">
            <label for="override-reason">Why</label>
            <textarea id="override-reason" rows={3} maxLength={2000} required value={reason} onInput={e => setReason((e.target as HTMLTextAreaElement).value)} />
          </div>
          <div class="row">
            <button type="submit" disabled={busy}>{busy ? 'Saving…' : 'Save the record'}</button>
            <button type="button" class="quiet" onClick={() => setEditing(false)} disabled={busy}>Cancel</button>
          </div>
        </form>
      )}
      {error && <p class="field-error" role="alert">{error}</p>}
    </>
  );
}

// ---- decisions (FR-2.16) ---------------------------------------------------

const PAGE = 50;
const exactTime = (iso: string) => {
  const d = new Date(iso);
  return isNaN(d.getTime()) ? iso : d.toLocaleString(undefined, { dateStyle: 'medium', timeStyle: 'medium' });
};
const took = (micros: number) => (micros < 1000 ? `${micros} µs` : `${(micros / 1000).toFixed(micros < 10000 ? 1 : 0)} ms`);
const span = (seconds: number) => (seconds >= 172800 ? `${Math.round(seconds / 86400)} days` : seconds >= 7200 ? `${Math.round(seconds / 3600)} hours` : `${Math.max(1, Math.round(seconds / 60))} minutes`);
// A datetime-local value is local time without a zone.
const instant = (local: string) => { const d = new Date(local); return local && !isNaN(d.getTime()) ? d.toISOString() : undefined; };

function Decisions({ go }: { go: (to: string) => void }) {
  const everywhere = canEverywhere('audit');
  const [policies, setPolicies] = useState<PolicySummary[] | null>(null);
  const [form, setForm] = useState({ policy: '', outcome: '', status: '', kind: '', from: '', to: '' });
  const [applied, setApplied] = useState<DecisionFilter | null>(null);
  const [list, setList] = useState<DecisionSummary[] | null>(null);
  const [more, setMore] = useState(false);
  const [info, setInfo] = useState<{ enabled: boolean; retentionSeconds: number } | null>(null);
  const [error, setError] = useState('');
  const [open, setOpen] = useState<StoredDecision | null>(null);
  const detail = useRef<HTMLElement>(null);

  const filterOf = (f: typeof form): DecisionFilter => ({
    policy: f.policy, outcome: f.outcome.trim(), status: f.status, from: instant(f.from), to: instant(f.to),
    shadow: f.kind === 'answers' ? false : f.kind === 'shadow' || f.kind === 'differs' ? true : undefined, differs: f.kind === 'differs' ? true : undefined,
  });
  useEffect(() => {
    api.listPolicies('').then(all => {
      // A role limited to a namespace reads the decisions of one of its policies at a time.
      const mine = all.filter(p => canIn('audit', p.namespace ?? ''));
      setPolicies(mine);
      const start = { ...form, policy: everywhere ? '' : (mine[0]?.id ?? '') };
      setForm(start);
      if (everywhere || mine.length > 0) setApplied(filterOf(start)); else setList([]);
    }).catch(e => setError(message(e)));
  }, []);
  useEffect(() => {
    if (!applied) return;
    let live = true;
    setError('');
    api.listDecisions({ ...applied, limit: PAGE }).then(r => {
      if (!live) return;
      setList(r.decisions); setMore(r.decisions.length === PAGE); setInfo({ enabled: r.enabled, retentionSeconds: r.retentionSeconds });
    }).catch(e => { if (live) { setError(message(e)); setList([]); } });
    return () => { live = false; };
  }, [applied]);
  const older = () => {
    if (!applied || !list || list.length === 0) return;
    api.listDecisions({ ...applied, limit: PAGE, before: list[list.length - 1].id }).then(r => { setList([...list, ...r.decisions]); setMore(r.decisions.length === PAGE); }).catch(e => setError(message(e)));
  };
  const show = (id: string) => {
    setError('');
    api.getDecision(id).then(d => { setOpen(d); setTimeout(() => detail.current?.focus(), 0); }).catch(e => setError(message(e)));
  };
  const set = (k: keyof typeof form) => (e: Event) => setForm({ ...form, [k]: (e.target as HTMLInputElement | HTMLSelectElement).value });
  const filtered = applied && Object.entries(applied).some(([k, v]) => v !== undefined && v !== '' && !(k === 'policy' && !everywhere));
  const record = open?.record;

  return (
    <main class="content wide">
      <h1>Decisions</h1>
      <p class="section-note">
        What the decision runtimes answered, newest first, as they reported it.
        {info?.enabled && info.retentionSeconds > 0 ? ` A decision is kept for ${span(info.retentionSeconds)}.` : ''}
      </p>
      {error && <p class="field-error" role="alert">{error}</p>}
      {info && !info.enabled ? (
        <section class="card">
          <p>The decision store is switched off, so there is nothing to show.</p>
          <p class="section-note">To keep decisions here, set <code>studio.decisions.enabled</code> on Studio and <code>verdict.decisionLog.ship.enabled</code> on the runtimes.</p>
        </section>
      ) : (
        <>
          <form class="card filters" onSubmit={e => { e.preventDefault(); setOpen(null); setApplied(filterOf(form)); }}>
            <div class="field">
              <label for="dec-policy">Policy</label>
              <select id="dec-policy" value={form.policy} onChange={set('policy')}>
                {everywhere && <option value="">All policies</option>}
                {(policies ?? []).map(p => <option key={p.id} value={p.id}>{p.id}</option>)}
              </select>
            </div>
            <div class="field">
              <label for="dec-outcome">Outcome</label>
              <input id="dec-outcome" type="text" class="code" value={form.outcome} placeholder="for example DENY" spellcheck={false} onInput={set('outcome')} />
            </div>
            <div class="field">
              <label for="dec-status">Result</label>
              <select id="dec-status" value={form.status} onChange={set('status')}>
                <option value="">Any result</option>
                <option value="FIRED">A rule or the default decided (FIRED)</option>
                <option value="NOT_APPLICABLE">Nothing applied (NOT_APPLICABLE)</option>
                <option value="INDETERMINATE">Failed (INDETERMINATE)</option>
                <option value="ESCALATE">Escalated (ESCALATE)</option>
              </select>
            </div>
            <div class="field">
              <label for="dec-kind">Show</label>
              <select id="dec-kind" value={form.kind} onChange={set('kind')}>
                <option value="">Answers and shadow results</option>
                <option value="answers">Only what callers received</option>
                <option value="shadow">Only shadow results</option>
                <option value="differs">Shadow results that differ</option>
              </select>
            </div>
            <div class="field">
              <label for="dec-from">From</label>
              <input id="dec-from" type="datetime-local" value={form.from} onInput={set('from')} />
            </div>
            <div class="field">
              <label for="dec-to">Until</label>
              <input id="dec-to" type="datetime-local" value={form.to} onInput={set('to')} />
            </div>
            <div class="filter-actions"><button type="submit" class="primary">Apply filters</button></div>
          </form>
          <section class="card">
            {!list && !error && <p role="status">Loading…</p>}
            {list && list.length === 0 && !error && (
              filtered ? <p class="empty" role="status">No decision matches these filters.</p>
                : !everywhere && (policies ?? []).length === 0 ? <p class="empty" role="status">There is no policy whose decisions you may read.</p>
                : <><p class="empty" role="status">No decision has arrived yet.</p><p class="section-note">Decisions appear here once a runtime with <code>verdict.decisionLog.ship.enabled</code> answers a request.</p></>
            )}
            {list && list.length > 0 && (
              <>
                <p role="status">{list.length}{more ? ' or more' : ''} {list.length === 1 && !more ? 'decision' : 'decisions'}.</p>
                <div class="scroll-x">
                  <table class="fleet decisions">
                    <thead><tr><th scope="col">Time</th><th scope="col">Policy</th><th scope="col">Result</th><th scope="col">Runtime</th><th scope="col">Caller</th><th scope="col">Took</th><th scope="col"><span class="visually-hidden">Trace</span></th></tr></thead>
                    <tbody>
                      {list.map(d => (
                        <tr key={d.id} class={open?.id === d.id ? 'current' : undefined}>
                          <td>{exactTime(d.time)}</td>
                          <td>
                            <a href={`/policies/${d.policy}`} onClick={e => { e.preventDefault(); go(`/policies/${d.policy}`); }}>{d.policy}</a>
                            <span class="sub">version {d.version}</span>
                          </td>
                          <td>
                            <span class={`status ${d.status.toLowerCase()}`}>{d.status}</span>{' '}
                            {d.outcome !== undefined && <code class="outcome">{d.outcome}</code>}
                            {d.shadow && <span class="sub">{d.differs ? 'Shadow result, differs from the answer' : 'Shadow result, not returned'}</span>}
                            {!d.shadow && d.mode === 'advisory' && <span class="sub">Advisory, not binding</span>}
                          </td>
                          <td>{d.runtime ?? ''}<span class="sub">{d.environment}</span></td>
                          <td>{d.caller ?? ''}{d.interface && <span class="sub">{d.interface}</span>}</td>
                          <td>{took(d.latencyMicros)}</td>
                          <td><button type="button" class="quiet" aria-label={`Trace of the decision of ${d.policy} at ${exactTime(d.time)}`} aria-expanded={open?.id === d.id} onClick={() => show(d.id)}>Trace</button></td>
                        </tr>
                      ))}
                    </tbody>
                  </table>
                </div>
                {more && <button type="button" onClick={older}>Show older decisions</button>}
              </>
            )}
          </section>
          {open && record && (
            <section class="card" ref={detail} tabIndex={-1} aria-label="Decision">
              <div class="row spread">
                <h2>{open.policy}, version {open.version}</h2>
                <button type="button" class="quiet" onClick={() => setOpen(null)}>Close</button>
              </div>
              <p class="section-note">
                Decided {exactTime(open.time)} in {open.environment}{open.runtime ? ` by ${open.runtime}` : ''}, in {took(open.latencyMicros)}
                {open.caller ? `, for ${open.caller}` : ''}{open.interface ? ` over ${open.interface}` : ''}.
              </p>
              {open.shadow && (
                <p class="aside">
                  This is what a shadow version said. The caller did not receive it.
                  {record.answered ? <> Version {record.answered.version} answered <code>{record.answered.status}{record.answered.outcome !== undefined ? ` ${JSON.stringify(record.answered.outcome)}` : ''}</code>, which is {record.answered.differs ? 'different' : 'the same'}.</> : ' The policy had no version that answers.'}
                </p>
              )}
              <h3>Input</h3>
              {record.input ? <pre>{JSON.stringify(record.input, null, 2)}</pre> : <p class="empty">The runtime does not record inputs (<code>verdict.decisionLog.includeInput</code>).</p>}
              <h3>Output</h3>
              <OutputView output={record.output} />
              {record.decidedBy && record.decidedBy.length > 0 && <p class="section-note">The answer came from {record.decidedBy.length === 1 ? 'rule' : 'rules'} {record.decidedBy.map((r, i) => <>{i > 0 && ', '}<code>{r}</code></>)}.</p>}
              {!open.shadow && <OverrideForm decision={open} changed={o => setOpen({ ...open, override: o })} />}
            </section>
          )}
        </>
      )}
    </main>
  );
}

// staged says, after a change reached an environment, whether it is being
// rolled out in steps there.
async function staged(environment: string): Promise<string> {
  try {
    const r = (await api.listEnvironments()).find(e => e.name === environment)?.rollout;
    return r ? ` It is being rolled out: ${r.share} percent of the runtimes of ${environment} get it, the others keep what they have. Raise the share or roll back on the Runtimes page.` : '';
  } catch { return ''; }
}

// Rollouts: the environments that take changes in steps, with the one
// step that raises the share and the one that takes the change back.
function Rollouts(props: { environments: Environment[]; changed: () => void }) {
  const [busy, setBusy] = useState('');
  const [error, setError] = useState('');
  const [notice, setNotice] = useState('');
  const may = canEverywhere('publish');
  const act = (key: string, question: string, run: () => Promise<Environment>, done: (e: Environment) => string) => {
    if (!confirm(question)) return;
    setBusy(key); setError(''); setNotice('');
    run().then(e => { setNotice(done(e)); props.changed(); }).catch(e => setError(message(e))).finally(() => setBusy(''));
  };
  const next = (share: number) => [25, 50, 75].find(n => n > share);
  const shown = props.environments.filter(e => e.bundle && (e.rollout || e.initialShare));
  const others = props.environments.filter(e => e.bundle && !e.rollout && !e.initialShare);
  if (shown.length === 0 && (!may || others.length === 0)) return null;
  const rollBack = (e: Environment) => act(`back:${e.name}`,
    e.rollout
      ? `Roll ${e.name} back? The versions from before this rollout become active again and every runtime of ${e.name} gets them, the ${e.rollout.share} percent that have the change included.`
      : `Roll ${e.name} back? The newest change to ${e.name} is undone: the policy it touched goes back to the version it had before, for every runtime of ${e.name}.`,
    () => api.rollBackEnvironment(e.name),
    r => `${e.name} is rolled back. Every runtime gets bundle ${shortHash(r.bundle ?? '')}.`);
  return (
    <section class="card" aria-labelledby="rollouts-title">
      <h2 id="rollouts-title">Rollout</h2>
      {error && <p class="field-error" role="alert">{error}</p>}
      {notice && <p class="notice" role="status">{notice}</p>}
      {shown.map(e => {
        const r = e.rollout;
        const step = r ? next(r.share) : undefined;
        return (
          <div class="rollout" key={e.name}>
            <h3>{e.name}</h3>
            {r ? (
              <>
                <p>
                  <strong>{r.share} percent</strong> of the runtimes get bundle <code title={r.bundle}>{shortHash(r.bundle)}</code>; the others keep <code title={r.stableBundle}>{shortHash(r.stableBundle)}</code>.
                  <span class="sub">Started {when(r.startedAt)} by {r.startedBy}. Of the runtimes seen lately, {r.runtimesInShare} {r.runtimesInShare === 1 ? 'is' : 'are'} in the share and {r.runtimesOutside} {r.runtimesOutside === 1 ? 'is' : 'are'} not.</span>
                </p>
                <div class="share-bar" role="img" aria-label={`${r.share} percent of the runtimes get the new bundle`}><span style={{ width: `${r.share}%` }} /></div>
                {may && (
                  <div class="actions">
                    {step && <button type="button" disabled={busy !== ''} onClick={() => act(`raise:${e.name}`, `Give the new bundle to ${step} percent of the runtimes of ${e.name}? The share cannot be lowered again, only rolled back.`, () => api.raiseRollout(e.name, step), () => `${step} percent of the runtimes of ${e.name} now get the new bundle.`)}>Raise to {step} percent</button>}
                    <button type="button" class="primary" disabled={busy !== ''} onClick={() => act(`all:${e.name}`, `Give the new bundle to every runtime of ${e.name}? This ends the rollout.`, () => api.raiseRollout(e.name, 100), () => `The rollout in ${e.name} is complete: every runtime gets the bundle.`)}>Give to all</button>
                    <button type="button" class="danger" disabled={busy !== ''} onClick={() => rollBack(e)}>Roll back</button>
                  </div>
                )}
              </>
            ) : (
              <>
                <p>No rollout in progress. The next change to {e.name} first reaches {e.initialShare} percent of its runtimes.</p>
                {may && <div class="actions"><button type="button" class="danger" disabled={busy !== ''} onClick={() => rollBack(e)}>Undo the last change</button></div>}
              </>
            )}
          </div>
        );
      })}
      {may && others.map(e => (
        <div class="rollout" key={e.name}>
          <h3>{e.name}</h3>
          <p>Every change to {e.name} reaches all its runtimes at once.</p>
          <div class="actions"><button type="button" class="danger" disabled={busy !== ''} onClick={() => rollBack(e)}>Undo the last change</button></div>
        </div>
      ))}
    </section>
  );
}

function Fleet() {
  const [list, setList] = useState<Runtime[] | null>(null);
  const [environments, setEnvironments] = useState<Environment[]>([]);
  const [error, setError] = useState('');
  const [now, setNow] = useState(Date.now());
  const [reload, setReload] = useState(0);
  useEffect(() => {
    let live = true;
    const load = () => {
      api.listRuntimes().then(l => { if (live) { setList(l); setNow(Date.now()); setError(''); } }).catch(e => { if (live) setError(message(e)); });
      api.listEnvironments().then(l => { if (live) setEnvironments(l); }).catch(() => { /* the runtimes are still worth showing */ });
    };
    load();
    const t = setInterval(load, 5000);
    return () => { live = false; clearInterval(t); };
  }, [reload]);
  const count = (s: Runtime['status']) => (list ?? []).filter(r => r.status === s).length;
  const attention = (list ?? []).filter(r => r.status !== 'healthy').length;
  return (
    <main class="content wide">
      <h1>Runtimes</h1>
      <p class="section-note">The decision runtimes that asked this Studio for a bundle in the last day, as of their last request. The list refreshes every few seconds.</p>
      {error && <p class="field-error" role="alert">{error}</p>}
      {!list && !error && <p role="status">Loading…</p>}
      <Rollouts environments={environments} changed={() => setReload(n => n + 1)} />
      {list && list.length === 0 && (
        <section class="card">
          <p>No runtime has asked for a bundle yet.</p>
          <p class="section-note">A runtime appears here once it polls this Studio's bundle endpoint. Runtimes that only read a bundle file, or have reporting switched off, are not listed.</p>
        </section>
      )}
      {list && list.length > 0 && (
        <section class="card">
          <p role="status">
            <strong>{list.length} {list.length === 1 ? 'runtime' : 'runtimes'}.</strong>{' '}
            {attention === 0 ? 'All are up to date.' : (['behind', 'failing', 'silent'] as const).filter(s => count(s) > 0).map(s => `${count(s)} ${runtimeState[s].label.toLowerCase()}`).join(', ') + '.'}
          </p>
          <div class="scroll-x">
            <table class="fleet">
              <thead><tr><th scope="col">Instance</th><th scope="col">Environment</th><th scope="col">State</th><th scope="col">Bundle</th><th scope="col">Last request</th><th scope="col">Notification</th></tr></thead>
              <tbody>
                {list.map(r => (
                  <tr key={r.id}>
                    <th scope="row"><code>{r.id}</code>{r.startedAt && <span class="sub">started {when(r.startedAt)}</span>}</th>
                    <td>{r.environment}{r.rollout && <span class="sub">{r.rollout === 'new' ? 'in the rollout share' : 'outside the rollout share'}</span>}</td>
                    <td>
                      <span class={runtimeState[r.status].chip} title={`This runtime ${runtimeState[r.status].means}.`}>{runtimeState[r.status].label}</span>
                      {r.lastError && <span class="sub field-error">{r.lastError}</span>}
                    </td>
                    <td>
                      {r.bundle ? <code title={r.bundle}>{shortHash(r.bundle)}</code> : 'none'}
                      {r.expectedBundle && r.bundle !== r.expectedBundle && <span class="sub">{r.rollout === 'stable' ? 'is meant to keep' : 'current is'} <code title={r.expectedBundle}>{shortHash(r.expectedBundle)}</code></span>}
                      {!r.expectedBundle && <span class="sub">nothing is deployed to {r.environment}</span>}
                    </td>
                    <td>{ago(r.lastSeen, now)}{r.pollSeconds ? <span class="sub">asks every {r.pollSeconds < 120 ? `${r.pollSeconds} s` : `${Math.round(r.pollSeconds / 60)} min`}</span> : null}</td>
                    <td>{r.push === 'connected' ? 'Listening' : r.push === 'disconnected' ? 'Stream down, polling' : 'Polling only'}</td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        </section>
      )}
    </main>
  );
}

// ---- shell -----------------------------------------------------------

function App() {
  const [path, go] = useRoute();
  const [auth, setAuth] = useState<AuthInfo | null>(null);
  const [session, setSession] = useState<Session | null>(null);
  const [signedOut, setSignedOut] = useState(false);
  const [ended, setEnded] = useState(false);
  const [problem, setProblem] = useState('');
  const [attempts, setAttempts] = useState(0);
  const [refresh, setRefresh] = useState(0);
  const [environments, setEnvironments] = useState<Environment[]>([]);
  useEffect(() => {
    setUnauthenticatedHandler(() => { setEnded(hasToken()); clearToken(); setSession(null); setSignedOut(true); });
    (async () => {
      let info: AuthInfo = { mode: 'token' };
      try { info = await api.getAuth(); } catch (e) { setProblem(message(e)); }
      if (info.mode === 'oidc' && returning()) {
        try { setToken((await finishSignIn()).token ?? ''); } catch (e) { clearToken(); setProblem(message(e)); }
      }
      if (info.mode === 'oidc' && !hasToken()) setSignedOut(true);
      setAuth(info);
    })();
  }, []);
  // Who is signed in and what they may do, read again after every sign-in.
  useEffect(() => {
    if (!auth || signedOut) return;
    let live = true;
    api.getSession().then(s => { if (live) { setPermissions(s.permissions, s.namespacePermissions ?? {}); setSession(s); setProblem(''); if (canAnywhere('read')) api.listEnvironments().then(l => { if (live) setEnvironments(l); }).catch(() => { /* the history then shows one environment */ }); } }).catch(e => { if (live && !(e instanceof ApiError && e.status === 401)) setProblem(message(e)); });
    return () => { live = false; };
  }, [auth, signedOut, attempts]);

  if (!auth) return <main class="signin"><p role="status">Loading…</p></main>;
  if (signedOut) {
    return auth.mode === 'oidc'
      ? <ProviderSignIn auth={auth} problem={problem} ended={ended} />
      : <SignIn failed={attempts > 0} onDone={() => { setAttempts(a => a + 1); setSignedOut(false); setRefresh(r => r + 1); }} />;
  }
  if (!session) return <main class="signin"><p role={problem ? 'alert' : 'status'}>{problem || 'Loading…'}</p></main>;

  const match = /^\/policies\/([a-z0-9-]+)$/.exec(path);
  const selected = match?.[1];
  const changed = () => setRefresh(r => r + 1);
  const signOut = () => { clearToken(); setPermissions([]); setSession(null); setAttempts(0); setEnded(false); setProblem(''); setSignedOut(true); };
  return (
    <div class="shell">
      <header class="topbar">
        <a href="/" class="brand" onClick={e => { e.preventDefault(); go('/'); }}>Policy Manager <span>Studio</span></a>
        <div class="row">
          {canAnywhere('read') && <a href="/reviews" class={path === '/reviews' ? 'toplink current' : 'toplink'} aria-current={path === '/reviews' ? 'page' : undefined} onClick={e => { e.preventDefault(); go('/reviews'); }}>Reviews</a>}
          {canAnywhere('audit') && <a href="/decisions" class={path === '/decisions' ? 'toplink current' : 'toplink'} aria-current={path === '/decisions' ? 'page' : undefined} onClick={e => { e.preventDefault(); go('/decisions'); }}>Decisions</a>}
          {canAnywhere('read') && <a href="/fleet" class={path === '/fleet' ? 'toplink current' : 'toplink'} aria-current={path === '/fleet' ? 'page' : undefined} onClick={e => { e.preventDefault(); go('/fleet'); }}>Runtimes</a>}
          {auth.mode === 'oidc' && <span class="who">{session.actor} · {session.roles.length ? session.roles.join(', ') : 'no role'}</span>}
          {auth.mode !== 'none' && <button type="button" class="quiet" onClick={signOut}>Sign out</button>}
        </div>
      </header>
      {!canAnywhere('read') ? (
        <main class="content welcome">
          <h1>No access yet</h1>
          <p>You are signed in as {session.actor}, but your account has no Studio role. Ask whoever manages access for one of these: viewer, author, reviewer, publisher, admin. Then sign out and in again.</p>
        </main>
      ) : path === '/fleet' ? <Fleet /> : path === '/reviews' ? <Reviews go={go} /> : path === '/decisions' && canAnywhere('audit') ? <Decisions go={go} /> : (
        <div class="layout">
          <PolicyList go={go} selected={selected} refresh={refresh} />
          {path === '/new' && canAnywhere('write') ? <NewPolicy go={go} created={changed} />
            : selected ? <Editor key={`${selected}:${attempts}`} id={selected} go={go} changed={changed} environments={environments} />
            : (
              <main class="content welcome">
                <h1>Policies</h1>
                <p>Choose a policy on the left{canAnywhere('write') ? ', or create one' : ''}. A policy is edited as a draft, tested here, and published as an immutable version that the decision runtime picks up at its next poll.</p>
                {canAnywhere('write') && <button type="button" class="primary" onClick={() => go('/new')}>New policy</button>}
              </main>
            )}
        </div>
      )}
    </div>
  );
}

render(<App />, document.getElementById('app')!);
