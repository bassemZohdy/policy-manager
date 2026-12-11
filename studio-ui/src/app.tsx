import { render } from 'preact';
import { useCallback, useEffect, useRef, useState } from 'preact/hooks';
import { ApiError, api, clearToken, setToken, setUnauthenticatedHandler } from './api';
import type { Doc, Draft, Issue, Output, PolicySummary, Profile, Validation, Version, VersionSummary } from './api';
import { IssueList, JsonField, TextField } from './fields';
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

// ---- policy list -----------------------------------------------------

function PolicyList(props: { go: (to: string) => void; selected?: string; refresh: number }) {
  const [q, setQ] = useState('');
  const [list, setList] = useState<PolicySummary[] | null>(null);
  const [error, setError] = useState('');
  useEffect(() => {
    let live = true;
    const t = setTimeout(() => {
      api.listPolicies(q).then(l => { if (live) { setList(l); setError(''); } }).catch(e => { if (live) setError(message(e)); });
    }, q ? 200 : 0);
    return () => { live = false; clearTimeout(t); };
  }, [q, props.refresh]);
  return (
    <nav class="sidebar" aria-label="Policies">
      <div class="sidebar-head">
        <button type="button" class="primary" onClick={() => props.go('/new')}>New policy</button>
        <label class="visually-hidden" for="search">Search policies</label>
        <input id="search" type="search" placeholder="Search policies" value={q} onInput={e => setQ((e.target as HTMLInputElement).value)} />
      </div>
      {error && <p class="field-error" role="alert">{error}</p>}
      {list && list.length === 0 && <p class="empty">{q ? 'No policy matches that search.' : 'No policies yet. Create the first one.'}</p>}
      <ul class="policy-list">
        {(list ?? []).map(p => (
          <li key={p.id}>
            <a href={`/policies/${p.id}`} class={p.id === props.selected ? 'selected' : ''} aria-current={p.id === props.selected ? 'page' : undefined}
              onClick={e => { e.preventDefault(); props.go(`/policies/${p.id}`); }}>
              <span class="policy-id">{p.id}</span>
              <span class="policy-meta">
                {p.latestVersion ? <span class="chip">v{p.latestVersion}</span> : <span class="chip muted">not published</span>}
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

function NewPolicy(props: { go: (to: string) => void; created: () => void }) {
  const [profiles, setProfiles] = useState<Profile[] | null>(null);
  const [profileId, setProfileId] = useState('');
  const [id, setId] = useState('');
  const [fields, setFields] = useState<Record<string, unknown>>({});
  const [error, setError] = useState('');
  const [busy, setBusy] = useState(false);
  useEffect(() => { api.listProfiles().then(setProfiles).catch(e => setError(message(e))); }, []);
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
      await api.createPolicy({ id, ...structuredClone(profile.template), ...fields });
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
      {output.obligations.length > 0 && <p><strong>Obligations:</strong> <code>{JSON.stringify(output.obligations)}</code></p>}
      <table class="trace">
        <caption>Trace: rules in the order they were evaluated</caption>
        <thead><tr><th scope="col">Rule</th><th scope="col">Result</th><th scope="col">Detail</th></tr></thead>
        <tbody>
          {t.evaluated.length === 0 && <tr><td colSpan={3}>No rule was evaluated.</td></tr>}
          {t.evaluated.map((n, i) => (
            <tr key={i}><td><code>{n.rule}</code></td><td><span class={`status ${n.status.toLowerCase()}`}>{n.status}</span>{n.skipped ? ' (skipped)' : ''}</td><td>{n.error ?? ''}</td></tr>
          ))}
        </tbody>
      </table>
      <details><summary>Full output (JSON)</summary><pre>{JSON.stringify(output, null, 2)}</pre></details>
    </div>
  );
}

function TestConsole({ doc }: { doc: Doc }) {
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
    </section>
  );
}

// ---- history ---------------------------------------------------------

function History({ id, refresh }: { id: string; refresh: number }) {
  const [versions, setVersions] = useState<VersionSummary[] | null>(null);
  const [open, setOpen] = useState<Version | null>(null);
  const [error, setError] = useState('');
  useEffect(() => { setOpen(null); api.listVersions(id).then(setVersions).catch(e => setError(message(e))); }, [id, refresh]);
  return (
    <section class="card">
      <h3>Published versions</h3>
      <p class="section-note">A published version never changes. Publishing a draft adds the next one.</p>
      {error && <p class="field-error" role="alert">{error}</p>}
      {versions && versions.length === 0 && <p class="empty">Not published yet.</p>}
      {versions && versions.length > 0 && (
        <table class="trace">
          <thead><tr><th scope="col">Version</th><th scope="col">Published</th><th scope="col">Bundle</th><th scope="col"><span class="visually-hidden">Open</span></th></tr></thead>
          <tbody>
            {versions.map(v => (
              <tr key={v.version}>
                <td>v{v.version}</td><td>{when(v.publishedAt)}</td><td><code title={v.bundle}>{shortHash(v.bundle)}</code></td>
                <td><button type="button" class="quiet" aria-expanded={open?.version === v.version}
                  onClick={() => (open?.version === v.version ? setOpen(null) : api.getVersion(id, v.version).then(setOpen).catch(e => setError(message(e))))}>
                  {open?.version === v.version ? 'Hide' : 'View'}</button></td>
              </tr>
            ))}
          </tbody>
        </table>
      )}
      {open && <><h4>Version {open.version}</h4><pre>{JSON.stringify(open.document, null, 2)}</pre></>}
    </section>
  );
}

// ---- editor ----------------------------------------------------------

type Tab = 'form' | 'raw' | 'test' | 'history';
const TABS: { id: Tab; label: string }[] = [{ id: 'form', label: 'Edit' }, { id: 'raw', label: 'Raw JSON' }, { id: 'test', label: 'Test' }, { id: 'history', label: 'History' }];

function Editor(props: { id: string; go: (to: string) => void; changed: () => void }) {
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
      setDraft(d); setDoc(d.document); setValidation(d.validation); setDirty(false);
    } catch (e) {
      setDraft(null);
      setError(e instanceof ApiError && e.code === 'NOT_FOUND' ? `There is no policy named ${id}.` : message(e));
    }
  }, [id]);
  useEffect(() => { setDraft(null); setNotice(''); setTab('form'); load(); }, [load]);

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
  const act = async (label: string, fn: () => Promise<void>) => {
    setBusy(label); setError(''); setNotice('');
    try { await fn(); } catch (e) {
      if (e instanceof ApiError && e.code === 'CONFLICT') setError('Someone else changed this draft since you opened it. Copy what you need from the raw view, then reload to see their version.');
      else if (e instanceof ApiError && e.code === 'INVALID_POLICY') { setError('The draft has errors and was not published. Nothing changed.'); if (e.details?.issues) setValidation({ valid: false, issues: e.details.issues }); } else setError(message(e));
    } finally { setBusy(''); }
  };
  const save = async (): Promise<Draft> => {
    const d = await api.saveDraft(id, doc, draft.revision);
    setDraft(d); setValidation(d.validation); setDirty(false); props.changed();
    return d;
  };
  const publish = () => act('publish', async () => {
    const d = dirty || !stored ? await save() : draft;
    const v = await api.publish(id, d.revision);
    await load(); setHistory(h => h + 1); props.changed();
    setNotice(`Published version ${v.version}. Runtimes pick up bundle ${shortHash(v.bundle)} at their next poll.`);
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
          <button type="button" onClick={() => act('save', async () => { await save(); setNotice('Draft saved.'); })} disabled={!dirty || !!busy}>{busy === 'save' ? 'Saving…' : 'Save draft'}</button>
          <button type="button" class="primary" onClick={publish} disabled={!!busy || errors > 0 || (!stored && !dirty)}
            title={errors > 0 ? 'Fix the errors first' : (!stored && !dirty ? 'There are no changes to publish' : '')}>{busy === 'publish' ? 'Publishing…' : (dirty ? 'Save and publish' : 'Publish')}</button>
          {(stored || dirty) && <button type="button" class="quiet danger" onClick={stored ? discard : () => load()} disabled={!!busy}>{stored ? 'Discard draft' : 'Undo changes'}</button>}
        </div>
      </header>
      <div aria-live="polite">
        {notice && <p class="notice">{notice}</p>}
        {error && <p class="field-error" role="alert">{error}</p>}
      </div>
      <p class={errors ? 'validity bad' : 'validity good'} role="status">
        {validation === null ? 'Checking…' : errors ? `${errors} ${errors === 1 ? 'error' : 'errors'} to fix before publishing` : (issues.length ? 'Valid, with warnings' : 'Valid')}
      </p>
      <div class="tabs" role="tablist" aria-label="Policy views">
        {TABS.map(t => (
          <button key={t.id} type="button" role="tab" id={`tab-${t.id}`} aria-selected={tab === t.id} aria-controls="tabpanel" class={tab === t.id ? 'tab selected' : 'tab'} onClick={() => setTab(t.id)}>{t.label}</button>
        ))}
      </div>
      <div id="tabpanel" role="tabpanel" aria-labelledby={`tab-${tab}`}>
        {tab === 'form' && (
          <>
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
        {tab === 'test' && <TestConsole doc={doc} />}
        {tab === 'history' && <History id={id} refresh={history} />}
      </div>
    </main>
  );
}

// ---- shell -----------------------------------------------------------

function App() {
  const [path, go] = useRoute();
  const [signedOut, setSignedOut] = useState(false);
  const [attempts, setAttempts] = useState(0);
  const [refresh, setRefresh] = useState(0);
  useEffect(() => { setUnauthenticatedHandler(() => setSignedOut(true)); }, []);
  if (signedOut) return <SignIn failed={attempts > 0} onDone={() => { setAttempts(a => a + 1); setSignedOut(false); setRefresh(r => r + 1); }} />;

  const match = /^\/policies\/([a-z0-9-]+)$/.exec(path);
  const selected = match?.[1];
  const changed = () => setRefresh(r => r + 1);
  return (
    <div class="shell">
      <header class="topbar">
        <a href="/" class="brand" onClick={e => { e.preventDefault(); go('/'); }}>Policy Manager <span>Studio</span></a>
        <button type="button" class="quiet" onClick={() => { clearToken(); setAttempts(0); setSignedOut(true); }}>Sign out</button>
      </header>
      <div class="layout">
        <PolicyList go={go} selected={selected} refresh={refresh} />
        {path === '/new' ? <NewPolicy go={go} created={changed} />
          : selected ? <Editor key={`${selected}:${attempts}`} id={selected} go={go} changed={changed} />
          : (
            <main class="content welcome">
              <h1>Policies</h1>
              <p>Choose a policy on the left, or create one. A policy is edited as a draft, tested here, and published as an immutable version that the decision runtime picks up at its next poll.</p>
              <button type="button" class="primary" onClick={() => go('/new')}>New policy</button>
            </main>
          )}
      </div>
    </div>
  );
}

render(<App />, document.getElementById('app')!);
