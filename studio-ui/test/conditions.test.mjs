// Unit test of the condition parser and printer behind the rule builder
// and the table editor.   node test/conditions.test.mjs
import { build } from 'esbuild';
import assert from 'node:assert/strict';
import { mkdtempSync, rmSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { fileURLToPath, pathToFileURL } from 'node:url';

const root = fileURLToPath(new URL('..', import.meta.url));
const dir = mkdtempSync(join(tmpdir(), 'studio-ui-test-'));
const out = join(dir, 'conditions.mjs');
await build({ entryPoints: [join(root, 'src', 'conditions.ts')], bundle: true, format: 'esm', outfile: out, logLevel: 'warning' });
const { parseCondition, printCondition, inputFields, slug } = await import(pathToFileURL(out).href);
rmSync(dir, { recursive: true, force: true });

const schema = {
  type: 'object',
  properties: {
    tier: { enum: ['standard', 'gold'] },
    amount: { type: 'number', minimum: 0 },
    count: { type: 'integer' },
    active: { type: 'boolean' },
    user: { type: 'object', properties: { role: { type: 'string' }, tags: { type: 'array' } } },
    'odd name': { type: 'string' },
    free: {},
  },
};
const fields = inputFields(schema);
assert.deepEqual(fields.map(f => `${f.path}:${f.kind}`), ['tier:string', 'amount:number', 'count:integer', 'active:boolean', 'user.role:string']);
assert.deepEqual(fields[0].options, ['standard', 'gold']);

// What the builder can show, and how it is written back.
const same = [
  'input.tier == "gold"',
  'input.tier != "gold" && input.amount >= 1000.0',
  'input.count < 5 && input.count > -2',
  'input.tier in ["standard", "gold"]',
  'input.user.role == "a \\"quoted\\" word"',
  'input.active == true',
  'true',
  'false',
];
for (const src of same) {
  const p = parseCondition(src);
  assert.ok(p, `${src} is a simple condition`);
  assert.equal(printCondition(p, fields), src);
}
// Other spellings of the same thing are normalized.
for (const [src, want] of [
  ['input.amount<1000', 'input.amount < 1000.0'],
  ['1000.0 > input.amount', 'input.amount < 1000.0'],
  ["input.tier == 'gold'", 'input.tier == "gold"'],
  ['input.active', 'input.active == true'],
  ['!input.active && true', 'input.active == false'],
  ['input.count == 3.0', 'input.count == 3'],
  ['input.other == 2.50', 'input.other == 2.5'],
  ['input.other in [1, 2]', 'input.other in [1, 2]'],
  ['false && input.tier == "gold"', 'false'],
]) {
  const p = parseCondition(src);
  assert.ok(p, `${src} is a simple condition`);
  assert.equal(printCondition(p, fields), want);
}
// What stays an expression.
for (const src of [
  '', 'input.a == "x" || input.b == "y"', '(input.a == 1)', 'input.a == input.b', 'input.n + 1 > 2', 'has(input.a)',
  'input.a.startsWith("x")', 'input["a"] == 1', '!(input.a == 1)', 'input.a in input.list', 'x == 1', 'input == 1',
  'input.a ==', '"a" == "a"', '1', 'input.a == 1u', 'input.a == "unterminated', "input.a == 'it\\'s'", 'input.a == 1 &&', 'input.a in ["x" "y"]',
]) {
  assert.equal(parseCondition(src), null, `${JSON.stringify(src)} is not a simple condition`);
}

assert.equal(slug('tier'), 'tier');
assert.equal(slug('user.role'), 'user-role');
assert.equal(slug('recipientDomain'), 'recipient-domain');
assert.equal(slug('2fa'), 'c-2fa');
console.log('conditions: parser and printer tests passed');
