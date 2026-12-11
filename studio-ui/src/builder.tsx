// The condition builder and the decision table editor (FR-2.9). Both write
// ordinary condition expressions into the policy document, so the raw view,
// the validation and the runtime see nothing special; they only spare the
// author from typing the simple ones.
import { useEffect, useId, useRef, useState } from 'preact/hooks';
import type { Doc, Issue } from './api';
import { IssueList, SelectField, issuesUnder } from './fields';
import { OPS, inputFields, kindOfTerm, parseCondition, printCondition, slug } from './conditions';
import type { InputField, Kind, Literal, Op, Parsed, Term } from './conditions';

type Update = (change: (doc: Doc) => void) => void;

function isObject(v: unknown): v is Doc {
  return typeof v === 'object' && v !== null && !Array.isArray(v);
}

// A comparison as the controls hold it: the value is text until it is
// written into the document.
interface Row { field: string; op: Op; text: string; kind: Kind; options?: Literal[] }

function describe(field: string, fields: InputField[], fallback: Kind): { kind: Kind; options?: Literal[] } {
  const f = fields.find(x => x.path === field);
  return f ? { kind: f.kind, options: f.options } : { kind: fallback };
}

// toRows returns null for the few simple conditions the controls cannot
// hold: a list entry with a comma or with spaces around it.
function toRows(p: Parsed, fields: InputField[]): Row[] | null {
  const rows: Row[] = [];
  for (const t of p.terms) {
    if (t.op === 'in' && t.values.some(v => typeof v === 'string' && (v.includes(',') || v !== v.trim() || v === ''))) return null;
    if (t.op === 'in' && t.values.length === 0) return null;
    if (t.values.some(v => typeof v !== typeof t.values[0])) return null;
    const d = describe(t.field, fields, kindOfTerm(t));
    const sameType = typeof t.values[0] === (d.kind === 'boolean' ? 'boolean' : d.kind === 'string' ? 'string' : 'number');
    if (!sameType) return null; // the constant is not of the field's type: leave it as written
    rows.push({ field: t.field, op: t.op, text: t.values.map(String).join(', '), ...d });
  }
  return rows;
}

function toLiteral(text: string, kind: Kind): { value?: Literal; error?: string } {
  const t = text.trim();
  if (kind === 'boolean') return { value: t === 'true' };
  if (kind === 'string') return { value: text };
  if (t === '' || !Number.isFinite(Number(t))) return { error: 'Enter a number' };
  if (kind === 'integer' && !Number.isInteger(Number(t))) return { error: 'Enter a whole number' };
  return { value: Number(t) };
}

function toTerm(r: Row): { term?: Term; error?: string } {
  const texts = r.op === 'in' ? r.text.split(',').map(s => s.trim()).filter(s => s !== '') : [r.text];
  if (texts.length === 0) return { error: 'Enter at least one value, separated by commas' };
  const values: Literal[] = [];
  for (const text of texts) {
    const l = toLiteral(text, r.kind);
    if (l.error) return { error: l.error };
    values.push(l.value as Literal);
  }
  return { term: { field: r.field, op: r.op, values, decimal: r.kind === 'number' } };
}

function startValue(d: { kind: Kind; options?: Literal[] }): string {
  if (d.options?.length) return String(d.options[0]);
  return d.kind === 'boolean' ? 'true' : d.kind === 'string' ? '' : '0';
}

function opsFor(kind: Kind) {
  return OPS.filter(o => o.kinds.includes(kind));
}

// ValueInput is the control for the constant of a comparison.
function ValueInput(props: { row: Row; label: string; error?: string; onText: (text: string) => void }) {
  const { row } = props;
  const id = useId();
  const described = props.error ? `${id}-err` : undefined;
  let control;
  if (row.kind === 'boolean') {
    control = (
      <select aria-label={props.label} value={row.text === 'true' ? 'true' : 'false'} onChange={e => props.onText((e.target as HTMLSelectElement).value)}>
        <option value="true">true</option><option value="false">false</option>
      </select>
    );
  } else if (row.options && row.op !== 'in') {
    const known = row.options.map(String);
    control = (
      <select aria-label={props.label} value={row.text} onChange={e => props.onText((e.target as HTMLSelectElement).value)}>
        {!known.includes(row.text) && <option value={row.text}>{row.text === '' ? 'Choose…' : `${row.text} (not a value of this field)`}</option>}
        {known.map(v => <option key={v} value={v}>{v}</option>)}
      </select>
    );
  } else {
    const numeric = row.kind !== 'string' && row.op !== 'in';
    control = (
      <input type={numeric ? 'number' : 'text'} step={numeric ? 'any' : undefined} aria-label={props.label} value={row.text} aria-invalid={!!props.error} aria-describedby={described}
        class={props.error ? 'invalid' : ''} placeholder={row.op === 'in' ? (row.options ? row.options.join(', ') : 'values, separated by commas') : ''}
        onInput={e => props.onText((e.target as HTMLInputElement).value)} />
    );
  }
  return <>{control}{props.error && <span class="field-error term-error" id={described}>{props.error}</span>}</>;
}

// ---- conditions of a rule -------------------------------------------------

export function ConditionBuilder(props: { label: string; value: string; schema: unknown; onChange: (v: string) => void }) {
  const fields = inputFields(props.schema);
  const read = (src: string) => { const p = parseCondition(src); const rows = p ? toRows(p, fields) : null; return rows && p ? { rows, never: p.never } : null; };
  const first = read(props.value);
  const [asText, setAsText] = useState(first === null);
  const [rows, setRows] = useState<Row[]>(first?.rows ?? []);
  const [never, setNever] = useState(first?.never ?? true);
  const [errors, setErrors] = useState<(string | undefined)[]>([]);
  const written = useRef(props.value);
  const id = useId();
  // The document changed from outside (another view, a reload, a moved rule).
  useEffect(() => {
    if (props.value === written.current) return;
    written.current = props.value;
    const next = read(props.value);
    if (next) { setRows(next.rows); setNever(next.never); setErrors([]); } else setAsText(true);
  }, [props.value]);

  const write = (text: string) => { written.current = text; props.onChange(text); };
  const apply = (nextRows: Row[], nextNever: boolean) => {
    setRows(nextRows); setNever(nextNever);
    const converted = nextRows.map(toTerm);
    setErrors(converted.map(c => c.error));
    if (converted.some(c => c.error)) return; // the document keeps the last complete condition
    write(printCondition({ never: nextRows.length === 0 && nextNever, terms: converted.map(c => c.term as Term) }, fields));
  };
  const change = (i: number, patch: Partial<Row>) => apply(rows.map((r, k) => (k === i ? { ...r, ...patch } : r)), never);
  const setField = (i: number, path: string) => {
    const d = describe(path, fields, rows[i].kind);
    const op = opsFor(d.kind).some(o => o.op === rows[i].op) ? rows[i].op : '==';
    change(i, { field: path, ...d, options: d.options, op, text: startValue(d) });
  };
  const add = () => {
    const f = fields.find(x => !rows.some(r => r.field === x.path)) ?? fields[0];
    apply([...rows, { field: f.path, op: '==', kind: f.kind, options: f.options, text: startValue(f) }], never);
  };

  if (asText) {
    const back = read(props.value);
    return (
      <div class="field wide">
        <label for={id}>{props.label}</label>
        <textarea id={id} class="code" rows={Math.min(8, Math.max(2, props.value.split('\n').length))} value={props.value} placeholder='input.tool == "send_email"'
          spellcheck={false} onInput={e => write((e.target as HTMLTextAreaElement).value)} />
        <p class="hint">A CEL expression over input that is true when the rule applies.</p>
        <div class="row">
          <button type="button" class="quiet" disabled={!back} onClick={() => { if (back) { setRows(back.rows); setNever(back.never); setErrors([]); setAsText(false); } }}>Use the builder</button>
          {!back && <span class="hint">The builder shows comparisons of a field with a value, joined by &amp;&amp;. This condition is more than that, so it stays an expression.</span>}
        </div>
      </div>
    );
  }
  return (
    <div class="field wide" role="group" aria-labelledby={id}>
      <span class="label" id={id}>{props.label}</span>
      {rows.length > 1 && <p class="hint">The rule applies when all of these are true.</p>}
      {rows.length > 0 && (
        <ul class="terms">
          {rows.map((r, i) => {
            const names = fields.map(f => f.path);
            return (
              <li key={i} class="term">
                <select aria-label={`Condition ${i + 1}: field`} value={r.field} onChange={e => setField(i, (e.target as HTMLSelectElement).value)}>
                  {!names.includes(r.field) && <option value={r.field}>{r.field} (not in the input fields)</option>}
                  {names.map(n => <option key={n} value={n}>{n}</option>)}
                </select>
                <select aria-label={`Condition ${i + 1}: comparison`} value={r.op} onChange={e => change(i, { op: (e.target as HTMLSelectElement).value as Op })}>
                  {opsFor(r.kind).map(o => <option key={o.op} value={o.op}>{o.label}</option>)}
                </select>
                <ValueInput row={r} label={`Condition ${i + 1}: value`} error={errors[i]} onText={text => change(i, { text })} />
                <button type="button" class="quiet" aria-label={`Remove condition ${i + 1}`} onClick={() => apply(rows.filter((_, k) => k !== i), true)}>Remove</button>
              </li>
            );
          })}
        </ul>
      )}
      {rows.length === 0 && (
        <div class="term">
          <label for={`${id}-none`}>With no conditions, this rule</label>
          <select id={`${id}-none`} value={never ? 'never' : 'always'} onChange={e => apply([], (e.target as HTMLSelectElement).value === 'never')}>
            <option value="never">never applies</option>
            <option value="always">always applies</option>
          </select>
        </div>
      )}
      <div class="row">
        <button type="button" disabled={fields.length === 0} onClick={add}>Add condition</button>
        <button type="button" class="quiet" onClick={() => setAsText(true)}>Write as an expression</button>
        {fields.length === 0 && <span class="hint">Add fields under Input to build conditions from them.</span>}
      </div>
    </div>
  );
}

// ---- decision table --------------------------------------------------------

// A cell holds at most one comparison of its column's field. Empty means
// any value. Anything else in the cell is shown as the expression it is.
function Cell(props: { source: string | undefined; field: InputField | undefined; label: string; onChange: (source: string | undefined) => void }) {
  const { field } = props;
  const read = (src: string | undefined): Row | 'any' | null => {
    if (src === undefined || src.trim() === '') return 'any';
    if (!field) return null;
    const p = parseCondition(src);
    if (!p || p.never || p.terms.length !== 1 || p.terms[0].field !== field.path) return null;
    return toRows(p, [field])?.[0] ?? null;
  };
  const [row, setRow] = useState(() => read(props.source));
  const [error, setError] = useState<string | undefined>();
  const written = useRef(props.source);
  useEffect(() => {
    if (props.source === written.current) return;
    written.current = props.source;
    setRow(read(props.source)); setError(undefined);
  }, [props.source, field?.path, field?.kind]);
  const write = (src: string | undefined) => { written.current = src; props.onChange(src); };

  if (row === null || !field) {
    return (
      <input type="text" class="code" aria-label={`${props.label}: expression`} value={props.source ?? ''} spellcheck={false} placeholder="any value"
        title="This cell holds an expression. Clear it to accept any value."
        onInput={e => { const v = (e.target as HTMLInputElement).value; write(v.trim() === '' ? undefined : v); }} />
    );
  }
  const apply = (next: Row) => {
    setRow(next);
    const c = toTerm(next);
    setError(c.error);
    if (c.term) write(printCondition({ never: false, terms: [c.term] }, [field]));
  };
  const start = (op: Op): Row => ({ field: field.path, op, kind: field.kind, options: field.options, text: startValue(field) });
  return (
    <span class="cell">
      <select aria-label={`${props.label}: comparison`} value={row === 'any' ? 'any' : row.op}
        onChange={e => {
          const v = (e.target as HTMLSelectElement).value;
          if (v === 'any') { setRow('any'); setError(undefined); write(undefined); } else apply(row === 'any' ? start(v as Op) : { ...row, op: v as Op });
        }}>
        <option value="any">any value</option>
        {opsFor(field.kind).map(o => <option key={o.op} value={o.op}>{o.label}</option>)}
      </select>
      {row !== 'any' && <ValueInput row={row} label={`${props.label}: value`} error={error} onText={text => apply({ ...row, text })} />}
    </span>
  );
}

function OutcomeCell(props: { then: Doc; outcomeType: Doc | undefined; label: string; edit: (fn: (t: Doc) => void) => void }) {
  const { then, outcomeType: t } = props;
  const shown = then.outcome === undefined ? '' : JSON.stringify(then.outcome);
  const [text, setText] = useState(shown);
  const [bad, setBad] = useState(false);
  const last = useRef(shown);
  useEffect(() => { if (shown !== last.current) { last.current = shown; setText(shown); setBad(false); } }, [shown]);
  if ('outcomeExpr' in then) {
    return <input type="text" class="code" aria-label={`${props.label}: outcome expression`} value={then.outcomeExpr ?? ''} spellcheck={false} onInput={e => props.edit(x => { x.outcomeExpr = (e.target as HTMLInputElement).value; })} />;
  }
  if (t?.kind === 'enum' && Array.isArray(t.values)) {
    const values: string[] = t.values.filter((v: unknown) => typeof v === 'string');
    const current = typeof then.outcome === 'string' ? then.outcome : '';
    return (
      <select aria-label={`${props.label}: outcome`} value={current} onChange={e => props.edit(x => { x.outcome = (e.target as HTMLSelectElement).value; })}>
        {!values.includes(current) && <option value={current}>{current === '' ? 'Choose…' : `${current} (not in the outcome type)`}</option>}
        {values.map(v => <option key={v} value={v}>{v}</option>)}
      </select>
    );
  }
  return (
    <input type="text" class={bad ? 'code invalid' : 'code'} aria-label={`${props.label}: outcome`} aria-invalid={bad} value={text} spellcheck={false}
      title='A JSON value: a number, "text", true, or an object.'
      onInput={e => {
        const v = (e.target as HTMLInputElement).value;
        setText(v);
        try { const parsed = JSON.parse(v); setBad(false); last.current = JSON.stringify(parsed); props.edit(x => { x.outcome = parsed; }); } catch { setBad(true); }
      }} />
  );
}

export function firstOutcome(doc: Doc): unknown {
  return doc.outcomeType?.kind === 'enum' ? doc.outcomeType.values?.[0] : 0;
}

// newTable is the body a policy gets when its author switches to a table.
export function newTable(doc: Doc): Doc | null {
  const f = inputFields(doc.inputSchema)[0];
  if (!f) return null;
  return { kind: 'table', hitPolicy: 'unique', columns: [{ id: slug(f.path), label: f.path }], rows: [{ id: 'row-1', when: {}, then: { outcome: firstOutcome(doc) } }] };
}

export function TableEditor({ doc, update, issues, toRules }: { doc: Doc; update: Update; issues: Issue[]; toRules: () => void }) {
  const body: Doc = doc.body;
  const columns: Doc[] = Array.isArray(body.columns) ? body.columns.filter(isObject) : [];
  const rows: Doc[] = Array.isArray(body.rows) ? body.rows.filter(isObject) : [];
  const fields = inputFields(doc.inputSchema);
  const [adding, setAdding] = useState('');
  // The field of a column is the one its cells compare; for a column
  // without such a cell, the input field that the column id was made from.
  const fieldOf = (col: Doc): InputField | undefined => {
    for (const r of rows) {
      const src = isObject(r.when) ? r.when[col.id] : undefined;
      const p = typeof src === 'string' ? parseCondition(src) : null;
      if (p && !p.never && p.terms.length === 1) {
        const t = p.terms[0];
        return fields.find(f => f.path === t.field) ?? { path: t.field, kind: kindOfTerm(t) };
      }
    }
    return fields.find(f => slug(f.path) === col.id);
  };
  const columnFields = columns.map(fieldOf);
  const free = fields.filter(f => !columnFields.some(c => c?.path === f.path) && !columns.some(c => c.id === slug(f.path)));
  const choice = free.some(f => f.path === adding) ? adding : (free[0]?.path ?? '');
  const prioritized = body.hitPolicy === 'priority';
  const isArray = doc.outcomeType?.kind === 'value' && doc.outcomeType.schema?.type === 'array';
  const general = issues.filter(i => !/^\/body\/rows\/\d+/.test(i.path));
  const editRow = (i: number, fn: (r: Doc) => void) => update(d => { fn(d.body.rows[i]); });
  const addRow = () => update(d => {
    const ids = new Set(d.body.rows.map((r: Doc) => r.id));
    let n = d.body.rows.length + 1;
    while (ids.has(`row-${n}`)) n++;
    d.body.rows.push({ id: `row-${n}`, when: {}, then: { outcome: firstOutcome(d) } });
  });
  const addColumn = () => update(d => { d.body.columns.push({ id: slug(choice), label: choice }); });
  const removeColumn = (id: string) => update(d => {
    d.body.columns = d.body.columns.filter((c: Doc) => c.id !== id);
    for (const r of d.body.rows) if (isObject(r.when)) delete r.when[id];
  });
  const span = columns.length + 4 + (prioritized ? 1 : 0);
  return (
    <section class="card">
      <h3>Decision table</h3>
      <p class="section-note">Each row is a rule. A row applies when every cell that is filled in is true; an empty cell accepts any value.</p>
      <div class="grid">
        <SelectField label="When several rows match" value={body.hitPolicy ?? 'unique'}
          options={[
            { value: 'unique', label: 'Unique: only one row may match; two matching rows are an error' },
            { value: 'first', label: 'First: the first matching row decides' },
            { value: 'priority', label: 'Priority: the matching row with the highest priority decides' },
            { value: 'collect', label: 'Collect: return the outcomes of all matching rows as a list', disabled: !isArray },
          ]}
          onChange={v => update(d => {
            d.body.hitPolicy = v;
            if (v !== 'priority') for (const r of d.body.rows ?? []) if (isObject(r)) delete r.priority;
          })} />
      </div>
      <div class="scroll-x">
        <table class="decision-table">
          <thead>
            <tr>
              <th scope="col">Row</th>
              {columns.map((c, k) => (
                <th scope="col" key={c.id}>
                  <input type="text" aria-label={`Heading of column ${k + 1}`} value={c.label ?? c.id}
                    onInput={e => update(d => { const v = (e.target as HTMLInputElement).value; if (v) d.body.columns[k].label = v; else delete d.body.columns[k].label; })} />
                  <span class="sub">{columnFields[k] ? <code>{columnFields[k]?.path}</code> : 'expressions'}
                    {columns.length > 1 && <button type="button" class="quiet danger" aria-label={`Remove column ${c.label ?? c.id}`} onClick={() => removeColumn(c.id)}>Remove</button>}
                  </span>
                </th>
              ))}
              <th scope="col">Outcome</th>
              <th scope="col">Reason</th>
              {prioritized && <th scope="col">Priority</th>}
              <th scope="col"><span class="visually-hidden">Move or remove</span></th>
            </tr>
          </thead>
          <tbody>
            {rows.map((r, i) => {
              const own = issuesUnder(issues, `/body/rows/${i}`);
              const name = `Row ${i + 1}`;
              const then: Doc = isObject(r.then) ? r.then : {};
              return (
                <>
                  <tr key={`r${i}`} class={own.some(x => x.severity === 'error') ? 'has-error' : own.length ? 'has-warning' : ''}>
                    <th scope="row"><input type="text" class="code" aria-label={`${name}: id`} value={r.id ?? ''} spellcheck={false} onInput={e => editRow(i, x => { x.id = (e.target as HTMLInputElement).value; })} /></th>
                    {columns.map((c, k) => (
                      <td key={c.id}>
                        <Cell source={isObject(r.when) && typeof r.when[c.id] === 'string' ? r.when[c.id] : undefined} field={columnFields[k]} label={`${name}, ${c.label ?? c.id}`}
                          onChange={src => editRow(i, x => { if (!isObject(x.when)) x.when = {}; if (src === undefined) delete x.when[c.id]; else x.when[c.id] = src; })} />
                      </td>
                    ))}
                    <td><OutcomeCell then={then} outcomeType={doc.outcomeType} label={name} edit={fn => editRow(i, x => { if (!isObject(x.then)) x.then = {}; fn(x.then); })} /></td>
                    <td><input type="text" aria-label={`${name}: reason`} value={then.reason ?? ''} onInput={e => editRow(i, x => { const v = (e.target as HTMLInputElement).value; if (v) x.then.reason = v; else delete x.then.reason; })} /></td>
                    {prioritized && (
                      <td><input type="number" step="1" aria-label={`${name}: priority`} value={r.priority === undefined ? '' : String(r.priority)} placeholder="0"
                        onInput={e => editRow(i, x => { const v = (e.target as HTMLInputElement).value; const n = Number(v); if (v.trim() !== '' && Number.isInteger(n)) x.priority = n; else delete x.priority; })} /></td>
                    )}
                    <td class="row-actions">
                      <button type="button" class="quiet" disabled={i === 0} aria-label={`Move ${name} up`} onClick={() => update(d => { const a = d.body.rows; const [x] = a.splice(i, 1); a.splice(i - 1, 0, x); })}>Up</button>
                      <button type="button" class="quiet" disabled={i === rows.length - 1} aria-label={`Move ${name} down`} onClick={() => update(d => { const a = d.body.rows; const [x] = a.splice(i, 1); a.splice(i + 1, 0, x); })}>Down</button>
                      <button type="button" class="quiet danger" disabled={rows.length === 1} aria-label={`Remove ${name}`} onClick={() => update(d => { d.body.rows.splice(i, 1); })}>Remove</button>
                    </td>
                  </tr>
                  {own.length > 0 && <tr key={`i${i}`} class="row-issues"><td colSpan={span}><IssueList issues={own} /></td></tr>}
                </>
              );
            })}
          </tbody>
        </table>
      </div>
      <IssueList issues={general} />
      <div class="row">
        <button type="button" onClick={addRow}>Add row</button>
        {free.length > 0 && (
          <>
            <label class="visually-hidden" for="new-column">Input field for a new column</label>
            <select id="new-column" value={choice} onChange={e => setAdding((e.target as HTMLSelectElement).value)}>
              {free.map(f => <option key={f.path} value={f.path}>{f.path}</option>)}
            </select>
            <button type="button" onClick={addColumn}>Add column</button>
          </>
        )}
        <button type="button" class="quiet" onClick={toRules}>Use a list of rules instead</button>
      </div>
    </section>
  );
}
