// Small form building blocks shared by the editor.
import type { ComponentChildren } from 'preact';
import { useEffect, useId, useRef, useState } from 'preact/hooks';
import type { Doc, Issue } from './api';

export function Field(props: { label: string; hint?: string; children: (id: string) => ComponentChildren; wide?: boolean }) {
  const id = useId();
  return (
    <div class={props.wide ? 'field wide' : 'field'}>
      <label for={id}>{props.label}</label>
      {props.children(id)}
      {props.hint && <p class="hint">{props.hint}</p>}
    </div>
  );
}

export function TextField(props: {
  label: string; value: string; onChange: (v: string) => void; hint?: string; placeholder?: string;
  readOnly?: boolean; code?: boolean; multiline?: boolean; wide?: boolean;
}) {
  return (
    <Field label={props.label} hint={props.hint} wide={props.wide}>
      {id => props.multiline
        ? <textarea id={id} class={props.code ? 'code' : ''} rows={Math.min(8, Math.max(2, props.value.split('\n').length))} value={props.value}
            placeholder={props.placeholder} spellcheck={!props.code} onInput={e => props.onChange((e.target as HTMLTextAreaElement).value)} />
        : <input id={id} type="text" class={props.code ? 'code' : ''} value={props.value} placeholder={props.placeholder} readOnly={props.readOnly}
            spellcheck={!props.code} onInput={e => props.onChange((e.target as HTMLInputElement).value)} />}
    </Field>
  );
}

export function SelectField(props: { label: string; value: string; options: { value: string; label: string; disabled?: boolean }[]; onChange: (v: string) => void; hint?: string }) {
  return (
    <Field label={props.label} hint={props.hint}>
      {id => (
        <select id={id} value={props.value} onChange={e => props.onChange((e.target as HTMLSelectElement).value)}>
          {props.options.map(o => <option key={o.value} value={o.value} disabled={o.disabled}>{o.label}</option>)}
        </select>
      )}
    </Field>
  );
}

// JsonField edits any JSON value as text. While the text does not parse,
// the last valid value stays in the document and the field says so.
export function JsonField(props: { label: string; value: unknown; onChange: (v: unknown) => void; hint?: string; rows?: number; wide?: boolean; allowEmpty?: boolean }) {
  const shown = props.value === undefined ? '' : JSON.stringify(props.value, null, 2);
  const [text, setText] = useState(shown);
  const [error, setError] = useState('');
  const last = useRef(shown);
  useEffect(() => {
    if (shown !== last.current) { last.current = shown; setText(shown); setError(''); }
  }, [shown]);
  const edit = (t: string) => {
    setText(t);
    if (t.trim() === '' && props.allowEmpty) { setError(''); last.current = ''; props.onChange(undefined); return; }
    try {
      const v = JSON.parse(t);
      setError('');
      last.current = JSON.stringify(v, null, 2);
      props.onChange(v);
    } catch {
      setError('Not valid JSON yet. The last valid value is kept until this parses.');
    }
  };
  const rows = props.rows ?? Math.min(12, Math.max(1, text.split('\n').length));
  return (
    <Field label={props.label} hint={props.hint} wide={props.wide}>
      {id => (
        <>
          <textarea id={id} class={error ? 'code invalid' : 'code'} rows={rows} value={text} spellcheck={false} aria-invalid={!!error}
            aria-describedby={error ? `${id}-err` : undefined} onInput={e => edit((e.target as HTMLTextAreaElement).value)} />
          {error && <p class="field-error" id={`${id}-err`}>{error}</p>}
        </>
      )}
    </Field>
  );
}

// OutcomeField edits one outcome value of the policy's outcome type.
export function OutcomeField(props: { label: string; outcomeType: Doc | undefined; value: unknown; onChange: (v: unknown) => void; hint?: string }) {
  const t = props.outcomeType;
  if (t?.kind === 'enum' && Array.isArray(t.values)) {
    const values: string[] = t.values.filter((v: unknown) => typeof v === 'string');
    const current = typeof props.value === 'string' ? props.value : '';
    const options = values.map(v => ({ value: v, label: v }));
    if (!values.includes(current)) options.unshift({ value: current, label: current === '' ? 'Choose…' : `${current} (not in the outcome type)` });
    return <SelectField label={props.label} hint={props.hint} value={current} options={options} onChange={props.onChange} />;
  }
  return <JsonField label={props.label} hint={props.hint ?? 'A JSON value: a number, "text", true, or an object.'} value={props.value} onChange={props.onChange} rows={1} />;
}

export function IssueList(props: { issues: Issue[] }) {
  if (props.issues.length === 0) return null;
  return (
    <ul class="issues">
      {props.issues.map((i, n) => (
        <li key={n} class={i.severity}>
          <span class="badge">{i.severity === 'error' ? 'Error' : 'Warning'}</span>
          <span class="issue-text">{i.message}{i.line ? ` (line ${i.line}, column ${i.column ?? 1})` : ''}</span>
          {i.path && <code class="issue-path">{i.path}</code>}
        </li>
      ))}
    </ul>
  );
}

export function issuesUnder(issues: Issue[], prefix: string): Issue[] {
  return issues.filter(i => i.path === prefix || i.path.startsWith(prefix + '/'));
}
