// Browser test of the policy model additions (FR-1.9, FR-1.10, FR-4.8,
// ADR-028): a policy takes a shared outcome type, asks another policy as
// one of its rules, and escalates when it cannot be evaluated. It builds
// and starts the real Studio binary with an in-memory Registry.
import { spawn, execFileSync } from 'node:child_process';
import { mkdtempSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { fileURLToPath } from 'node:url';
import assert from 'node:assert/strict';
import { createRequire } from 'node:module';

const { chromium } = createRequire(import.meta.url)('playwright');

const repo = fileURLToPath(new URL('../..', import.meta.url));
const dir = mkdtempSync(join(tmpdir(), 'studio-ui-model-'));
const bin = join(dir, 'studio');
const port = 22000 + Math.floor(Math.random() * 1000);
const token = 'ui-e2e-token-0123456789abcdef';
const base = `http://127.0.0.1:${port}`;
const shots = process.env.SCREENSHOT_DIR;

execFileSync('go', ['build', '-o', bin, './studio-api/cmd/studio'], { cwd: repo, stdio: 'inherit' });
const studio = spawn(bin, [], {
  env: { PATH: process.env.PATH, PM_STUDIO_REGISTRY_STORE: 'memory', PM_STUDIO_AUTH_TOKEN: token, PM_STUDIO_INTERFACES_LISTEN: `127.0.0.1:${port}`, PM_STUDIO_LOG_LEVEL: 'warn' },
  stdio: ['ignore', 'inherit', 'inherit'],
});

async function waitUp() {
  for (let i = 0; i < 100; i++) {
    try { if ((await fetch(`${base}/healthz`)).ok) return; } catch { /* not yet */ }
    await new Promise(r => setTimeout(r, 100));
  }
  throw new Error('Studio did not start');
}

const call = async (method, path, body) => {
  const r = await fetch(base + path, { method, headers: { Authorization: `Bearer ${token}`, 'Content-Type': 'application/json' }, body: body === undefined ? undefined : JSON.stringify(body) });
  const text = await r.text();
  assert.ok(r.ok, `${method} ${path}: ${r.status} ${text}`);
  return text ? JSON.parse(text) : undefined;
};

let browser;
let failed = false;
try {
  await waitUp();
  // What is there before the author starts: a shared outcome type, and a
  // published policy that uses it.
  await call('PUT', '/v1/outcome-types/decision', { description: 'Allow or deny', kind: 'enum', values: ['ALLOW', 'DENY'], closed: 'DENY', open: 'ALLOW' });
  await call('POST', '/v1/policies', { document: {
    id: 'shell-block', scope: { kind: 'agent-action' }, language: 'cel@1', mode: 'enforce',
    inputSchema: { type: 'object', properties: { tool: { type: 'string' } }, required: ['tool'] },
    outcomeType: { ref: 'decision' },
    body: { id: 'no-shell', when: 'input.tool == "shell"', then: { outcome: 'DENY', reason: 'Shell access is not allowed' } },
    default: { outcome: 'ALLOW' }, onIndeterminate: 'fail-closed',
  } });
  assert.equal((await call('POST', '/v1/policies/shell-block/publish')).version, 1);

  browser = await chromium.launch();
  const page = await browser.newPage({ viewport: { width: 1280, height: 900 } });
  const problems = [];
  page.on('pageerror', e => problems.push(`page error: ${e.message}`));
  page.on('console', m => { if (m.type() === 'error' && !m.text().includes('401')) problems.push(`console: ${m.text()}`); });
  page.on('dialog', d => d.accept());
  const shot = async name => { if (shots) await page.screenshot({ path: join(shots, `${name}.png`), fullPage: true }); };

  await page.goto(base);
  await page.getByLabel('Access token').fill(token);
  await page.getByRole('button', { name: 'Sign in' }).click();
  await page.getByRole('link', { name: /shell-block/ }).waitFor();

  await page.getByRole('button', { name: 'New policy' }).first().click();
  await page.getByRole('radio', { name: /Guardrail/ }).check();
  await page.getByLabel('Policy id').fill('tool-guardrail');
  await page.getByRole('button', { name: 'Create draft' }).click();
  await page.getByRole('heading', { name: 'tool-guardrail', level: 1 }).waitFor();
  await page.getByRole('button', { name: 'Add field' }).click();
  await page.getByLabel('Name of field 1').fill('tool');
  await page.getByLabel('Name of field 1').blur();
  await page.getByLabel('tool is required').check();

  // The outcome is the shared type: its definition is shown, not edited.
  await page.getByLabel('Defined').selectOption('decision');
  await page.getByText('To change it, change the shared type or define the outcome in this policy.').waitFor();
  assert.equal(await page.getByLabel('Decisions').count(), 0, 'a shared type is not edited in the policy');

  // One of the rules asks the other policy.
  await page.getByRole('button', { name: 'Ask another policy' }).click();
  assert.equal(await page.getByLabel('Policy to ask').inputValue(), 'shell-block');
  assert.equal(await page.getByLabel('Take from it').inputValue(), 'rules');
  await page.getByLabel('If the input is invalid or a rule fails').selectOption('escalate');
  await page.getByRole('status').filter({ hasText: /^Valid/ }).waitFor();

  await page.getByRole('tab', { name: 'Raw JSON' }).click();
  const raw = JSON.parse(await page.getByLabel('Document (JSON)').inputValue());
  assert.equal(raw.outcomeType.ref, 'decision');
  assert.deepEqual(raw.body.rules.at(-1), { kind: 'policy', id: 'rule-2', policy: 'shell-block', use: 'rules' });
  assert.equal(raw.onIndeterminate, 'escalate');

  // The other policy's rule decides, and the trace shows where it came from.
  await page.getByRole('tab', { name: 'Test' }).click();
  await page.getByLabel('Input').fill('{"tool": "shell"}');
  await page.getByRole('button', { name: 'Run', exact: true }).click();
  await page.locator('.output p').filter({ hasText: 'Shell access is not allowed' }).waitFor();
  await page.getByText('asked shell-block v1').waitFor();
  await page.getByRole('row', { name: /no-shell/ }).getByText('FIRED').waitFor();
  await shot('18-reference-trace');

  // When none of its rules applies, this policy goes on: its own default answers.
  await page.getByLabel('Input').fill('{"tool": "search"}');
  await page.getByRole('button', { name: 'Run', exact: true }).click();
  await page.getByText('default applied', { exact: true }).waitFor();

  // An input that cannot be evaluated is escalated, with the cause.
  await page.getByLabel('Input').fill('{"tool": 42}');
  await page.getByRole('button', { name: 'Run', exact: true }).click();
  await page.locator('.result-line .status.escalate').getByText('ESCALATE').waitFor();
  await page.locator('.output p').filter({ hasText: 'asks for the decision to be escalated' }).waitFor();
  await page.getByText('Why it failed:').waitFor();
  await shot('19-escalate');

  // Published, the version carries the definition of the shared type.
  await page.getByRole('tab', { name: 'Edit' }).click();
  await page.getByRole('button', { name: /^(Save and publish|Publish)$/ }).click();
  await page.getByText(/Published version 1\./).waitFor();
  const version = await call('GET', '/v1/policies/tool-guardrail/versions/1');
  assert.deepEqual(version.document.outcomeType, { ref: 'decision', kind: 'enum', values: ['ALLOW', 'DENY'], closed: 'DENY', open: 'ALLOW' });

  // A policy that would ask itself in a circle is refused where it is written.
  await page.getByRole('link', { name: /Policy Manager/ }).click();
  await page.getByRole('link', { name: /shell-block/ }).click();
  await page.getByRole('heading', { name: 'shell-block', level: 1 }).waitFor();

  // A rule can ask an evaluator outside the policy (FR-1.11). Studio has
  // none here, so a test run says that it is not available, and names it.
  await page.getByRole('button', { name: 'Ask an evaluator' }).click();
  await page.getByLabel('Evaluator', { exact: true }).fill('risk-engine');
  await page.getByLabel('Wait at most').fill('2 minutes');
  await page.locator('.rule .issues li.error').first().waitFor();
  await page.getByLabel('Wait at most').fill('300ms');
  await page.getByRole('status').filter({ hasText: /^Valid/ }).waitFor();
  await page.getByRole('tab', { name: 'Raw JSON' }).click();
  const leaf = JSON.parse(await page.getByLabel('Document (JSON)').inputValue()).body.rules.at(-1);
  assert.deepEqual(leaf, { kind: 'evaluator', id: 'rule-2', evaluator: 'risk-engine', type: 'engine', timeout: '300ms' });
  await page.getByRole('tab', { name: 'Test' }).click();
  await page.getByLabel('Input').fill('{"tool": "search"}');
  await page.getByRole('button', { name: 'Run', exact: true }).click();
  await page.getByText('asked the engine risk-engine').waitFor();
  await page.locator('.output p').filter({ hasText: 'EVALUATOR_UNAVAILABLE' }).waitFor();
  await shot('19-evaluator-leaf');

  // A classifier decides by thresholds that are part of the policy (FR-6.3).
  await page.getByRole('tab', { name: 'Edit' }).click();
  await page.getByLabel('Type', { exact: true }).selectOption('classifier');
  await page.getByRole('button', { name: 'Decide by label scores' }).click();
  await page.getByLabel('Text to classify').fill('tool');
  await page.getByLabel('Label 1', { exact: true }).fill('toxicity');
  await page.getByLabel('Score of label 1 is at least').fill('0.9');
  await page.getByLabel('Reason of label 1').fill('Abusive');
  await page.getByRole('button', { name: 'Add label' }).click();
  await page.getByLabel('Label 2', { exact: true }).fill('spam');
  await page.getByLabel('Score of label 2 is at least').fill('2');
  await page.locator('.rule .issues li.error').first().waitFor();
  await page.getByLabel('Score of label 2 is at least').fill('0.5');
  await page.getByRole('status').filter({ hasText: /^Valid/ }).waitFor();
  await shot('19b-classifier-leaf');
  await page.getByRole('tab', { name: 'Raw JSON' }).click();
  const classifier = JSON.parse(await page.getByLabel('Document (JSON)').inputValue()).body.rules.at(-1);
  assert.deepEqual(classifier.classify, { text: 'tool', labels: [
    { label: 'toxicity', atLeast: 0.9, then: { outcome: 'DENY', reason: 'Abusive' } },
    { label: 'spam', atLeast: 0.5, then: { outcome: 'DENY' } },
  ] });
  await page.getByRole('tab', { name: 'Edit' }).click();
  await page.getByRole('button', { name: 'Remove Rule 2: rule-2' }).click();

  await page.getByRole('button', { name: 'Ask another policy' }).click();
  await page.getByLabel('Policy to ask').selectOption('tool-guardrail');
  await page.getByRole('status').filter({ hasText: /error/ }).waitFor();
  await page.locator('.rule .issues li.error').filter({ hasText: /form a cycle/ }).first().waitFor();
  await shot('20-reference-cycle');

  assert.deepEqual(problems, [], 'the page logged errors');
  console.log('Model e2e passed: a policy took a shared outcome type, asked another policy as a rule, escalated an input it could not evaluate, and a cycle was refused');
} catch (e) {
  failed = true;
  console.error(e);
} finally {
  if (browser) await browser.close();
  studio.kill('SIGTERM');
}
process.exit(failed ? 1 : 0);
