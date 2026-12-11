// Conditions that the editor can show as fields and values instead of text
// (FR-2.9): a conjunction of comparisons between an input field and
// constants, the same form that Studio's static analysis follows
// (engine.Simple in core/engine). Anything else stays an expression.
import type { Doc } from './api';

export type Op = '==' | '!=' | '<' | '<=' | '>' | '>=' | 'in';
export type Literal = string | number | boolean;
export type Kind = 'string' | 'number' | 'integer' | 'boolean';

export interface Term {
  field: string; // without the leading "input.", for example user.tier
  op: Op;
  values: Literal[]; // one, or the list of "in"
  decimal: boolean; // a number was written with a decimal point
}
export interface Parsed { never: boolean; terms: Term[] }

export interface InputField { path: string; kind: Kind; options?: Literal[] }

export const OPS: { op: Op; label: string; kinds: Kind[] }[] = [
  { op: '==', label: 'is', kinds: ['string', 'number', 'integer', 'boolean'] },
  { op: '!=', label: 'is not', kinds: ['string', 'number', 'integer'] },
  { op: '<', label: 'is less than', kinds: ['number', 'integer'] },
  { op: '<=', label: 'is at most', kinds: ['number', 'integer'] },
  { op: '>', label: 'is greater than', kinds: ['number', 'integer'] },
  { op: '>=', label: 'is at least', kinds: ['number', 'integer'] },
  { op: 'in', label: 'is one of', kinds: ['string', 'number', 'integer'] },
];

const FLIP: Record<string, Op> = { '==': '==', '!=': '!=', '<': '>', '<=': '>=', '>': '<', '>=': '<=' };

type Token = { t: 'op'; v: string } | { t: 'lit'; v: Literal; decimal: boolean } | { t: 'path'; v: string } | { t: 'in' };

function tokenize(src: string): Token[] | null {
  const out: Token[] = [];
  let i = 0;
  while (i < src.length) {
    const rest = src.slice(i);
    const space = /^\s+/.exec(rest);
    if (space) { i += space[0].length; continue; }
    const op = /^(&&|==|!=|<=|>=|<|>|!|\[|\]|,)/.exec(rest);
    if (op) { out.push({ t: 'op', v: op[0] }); i += op[0].length; continue; }
    const num = /^-?\d+(\.\d+)?([eE][+-]?\d+)?(?![\w.])/.exec(rest);
    if (num) {
      const n = Number(num[0]);
      if (!Number.isFinite(n)) return null;
      out.push({ t: 'lit', v: n, decimal: /[.eE]/.test(num[0]) });
      i += num[0].length;
      continue;
    }
    if (rest[0] === '"' || rest[0] === "'") {
      const quote = rest[0];
      let j = 1;
      while (j < rest.length && rest[j] !== quote) j += rest[j] === '\\' ? 2 : 1;
      if (j >= rest.length) return null;
      const body = rest.slice(1, j);
      let value: string;
      if (!body.includes('\\')) value = body;
      else if (quote === '"') { try { value = JSON.parse(`"${body}"`); } catch { return null; } } else return null;
      if (/[\r\n]/.test(body)) return null;
      out.push({ t: 'lit', v: value, decimal: false });
      i += j + 1;
      continue;
    }
    const word = /^[A-Za-z_][A-Za-z0-9_]*(\.[A-Za-z_][A-Za-z0-9_]*)*/.exec(rest);
    if (!word) return null;
    if (word[0] === 'true' || word[0] === 'false') out.push({ t: 'lit', v: word[0] === 'true', decimal: false });
    else if (word[0] === 'in') out.push({ t: 'in' });
    else if (word[0].startsWith('input.')) out.push({ t: 'path', v: word[0].slice('input.'.length) });
    else return null;
    i += word[0].length;
  }
  return out;
}

// parseCondition returns the condition as terms, or null when it has any
// other form.
export function parseCondition(src: string): Parsed | null {
  const tokens = tokenize(src);
  if (!tokens || tokens.length === 0) return null;
  const out: Parsed = { never: false, terms: [] };
  let i = 0;
  const isOp = (k: number, v: string) => { const t = tokens[k]; return t?.t === 'op' && t.v === v; };
  const term = (): boolean => {
    const a = tokens[i];
    if (!a) return false;
    if (isOp(i, '!')) {
      const p = tokens[i + 1];
      if (p?.t !== 'path') return false;
      out.terms.push({ field: p.v, op: '==', values: [false], decimal: false });
      i += 2;
      return true;
    }
    if (a.t === 'lit') {
      const o = tokens[i + 1];
      const p = tokens[i + 2];
      if (o?.t === 'op' && FLIP[o.v] && p?.t === 'path') {
        out.terms.push({ field: p.v, op: FLIP[o.v], values: [a.v], decimal: a.decimal });
        i += 3;
        return true;
      }
      if (typeof a.v !== 'boolean') return false;
      if (!a.v) out.never = true;
      i += 1;
      return true;
    }
    if (a.t !== 'path') return false;
    const o = tokens[i + 1];
    if (o?.t === 'op' && FLIP[o.v]) {
      const lit = tokens[i + 2];
      if (lit?.t !== 'lit') return false;
      out.terms.push({ field: a.v, op: o.v as Op, values: [lit.v], decimal: lit.decimal });
      i += 3;
      return true;
    }
    if (o?.t === 'in') {
      if (!isOp(i + 2, '[')) return false;
      const values: Literal[] = [];
      let decimal = false;
      let k = i + 3;
      while (!isOp(k, ']')) {
        const lit = tokens[k];
        if (lit?.t !== 'lit') return false;
        values.push(lit.v);
        decimal = decimal || lit.decimal;
        k++;
        if (isOp(k, ',')) k++; else if (!isOp(k, ']')) return false;
      }
      out.terms.push({ field: a.v, op: 'in', values, decimal });
      i = k + 1;
      return true;
    }
    out.terms.push({ field: a.v, op: '==', values: [true], decimal: false });
    i += 1;
    return true;
  };
  if (!term()) return null;
  while (i < tokens.length) {
    if (!isOp(i, '&&')) return null;
    i++;
    if (!term()) return null;
  }
  if (out.never) out.terms = [];
  return out;
}

function literal(v: Literal, decimal: boolean): string {
  if (typeof v === 'string') return JSON.stringify(v);
  if (typeof v === 'boolean') return String(v);
  const text = String(v);
  return decimal && /^-?\d+$/.test(text) ? `${text}.0` : text;
}

// printCondition writes terms as an expression. A number is written the
// way the field's declared type needs it: with a decimal point for
// `number`, without for `integer`.
export function printCondition(p: Parsed, fields: InputField[]): string {
  if (p.never) return 'false';
  if (p.terms.length === 0) return 'true';
  return p.terms.map(t => {
    const kind = fields.find(f => f.path === t.field)?.kind;
    const decimal = kind === 'number' ? true : kind === 'integer' ? false : t.decimal;
    if (t.op === 'in') return `input.${t.field} in [${t.values.map(v => literal(v, decimal)).join(', ')}]`;
    return `input.${t.field} ${t.op} ${literal(t.values[0], decimal)}`;
  }).join(' && ');
}

// inputFields lists the fields of an input schema that a comparison with a
// constant makes sense for: text, numbers and booleans, also inside objects.
export function inputFields(schema: unknown, prefix = '', depth = 0): InputField[] {
  const out: InputField[] = [];
  const props = (schema as Doc | undefined)?.properties;
  if (typeof props !== 'object' || props === null || depth > 3) return out;
  for (const [name, raw] of Object.entries(props as Record<string, Doc>)) {
    if (!/^[A-Za-z_][A-Za-z0-9_]*$/.test(name) || typeof raw !== 'object' || raw === null) continue;
    const path = prefix + name;
    const options = Array.isArray(raw.enum) && raw.enum.length > 0 && raw.enum.every((v: unknown) => ['string', 'number', 'boolean'].includes(typeof v)) ? raw.enum as Literal[] : undefined;
    let kind: Kind | undefined;
    if (['string', 'number', 'integer', 'boolean'].includes(raw.type)) kind = raw.type;
    else if (options) kind = typeof options[0] === 'number' ? 'number' : typeof options[0] === 'boolean' ? 'boolean' : 'string';
    if (kind) out.push({ path, kind, options });
    else if (raw.type === 'object' || raw.properties) out.push(...inputFields(raw, `${path}.`, depth + 1));
  }
  return out;
}

// kindOfTerm says what a term compares, for a field the schema does not
// describe.
export function kindOfTerm(t: Term): Kind {
  const v = t.values[0];
  return typeof v === 'number' ? (t.decimal ? 'number' : 'integer') : typeof v === 'boolean' ? 'boolean' : 'string';
}

// slug turns a field path into an id for a table column.
export function slug(path: string): string {
  const s = path.replace(/([a-z0-9])([A-Z])/g, '$1-$2').toLowerCase().replace(/[^a-z0-9]+/g, '-').replace(/^-+|-+$/g, '');
  return /^[a-z]/.test(s) ? s : `c-${s || 'column'}`;
}
