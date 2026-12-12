// Browser test of the Phase 1 UI goal: a policy is created from scratch,
// tested and published using only the UI (FEAT-004.5). It builds and
// starts the real Studio binary with an in-memory Registry.
//   npm run e2e            (needs Go and Playwright's Chromium)
import { spawn, execFileSync } from 'node:child_process';
import { mkdtempSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { fileURLToPath } from 'node:url';
import assert from 'node:assert/strict';
import { createRequire } from 'node:module';

// Playwright is not a dependency of the UI: use the one installed on the
// machine (globally, or with `npm i --no-save playwright` in CI).
const { chromium } = createRequire(import.meta.url)('playwright');

const repo = fileURLToPath(new URL('../..', import.meta.url));
const dir = mkdtempSync(join(tmpdir(), 'studio-ui-e2e-'));
const bin = join(dir, 'studio');
const port = 18000 + Math.floor(Math.random() * 1000);
const token = 'ui-e2e-token-0123456789abcdef';
const base = `http://127.0.0.1:${port}`;
const shots = process.env.SCREENSHOT_DIR;

execFileSync('go', ['build', '-o', bin, './studio-api/cmd/studio'], { cwd: repo, stdio: 'inherit' });
const studio = spawn(bin, [], {
  env: { PATH: process.env.PATH, PM_STUDIO_REGISTRY_STORE: 'memory', PM_STUDIO_AUTH_TOKEN: token, PM_STUDIO_INTERFACES_LISTEN: `127.0.0.1:${port}`, PM_STUDIO_LOG_LEVEL: 'warn', PM_STUDIO_DISTRIBUTION_PUSH_SSE_ENABLED: 'true', PM_STUDIO_DECISIONS_ENABLED: 'true' },
  stdio: ['ignore', 'inherit', 'inherit'],
});

async function waitUp() {
  for (let i = 0; i < 100; i++) {
    try { if ((await fetch(`${base}/healthz`)).ok) return; } catch { /* not yet */ }
    await new Promise(r => setTimeout(r, 100));
  }
  throw new Error('Studio did not start');
}

let browser;
let verdict;
let failed = false;
try {
  await waitUp();
  browser = await chromium.launch();
  const page = await browser.newPage({ viewport: { width: 1280, height: 900 } });
  const problems = [];
  page.on('pageerror', e => problems.push(`page error: ${e.message}`));
  page.on('console', m => { if (m.type() === 'error' && !m.text().includes('401') && !m.text().includes('422')) problems.push(`console: ${m.text()}`); });
  page.on('dialog', d => d.accept());
  const rawDocument = async () => { await page.getByRole('tab', { name: 'Raw JSON' }).click(); return page.getByLabel('Document (JSON)').inputValue(); };
  const shot = async name => { if (shots) await page.screenshot({ path: join(shots, `${name}.png`), fullPage: true }); };

  // Sign in: a wrong token is refused, the right one opens Studio.
  await page.goto(base);
  await page.getByLabel('Access token').fill('wrong-token');
  await page.getByRole('button', { name: 'Sign in' }).click();
  await page.getByText('That token was not accepted').waitFor();
  await page.getByLabel('Access token').fill(token);
  await page.getByRole('button', { name: 'Sign in' }).click();
  await page.getByText('No policies yet').waitFor();

  // New policy from the guardrail profile.
  await page.getByRole('button', { name: 'New policy' }).first().click();
  await page.getByRole('radio', { name: /Guardrail/ }).check();
  await page.getByLabel('Policy id').fill('Bad Id');
  await page.getByText('Use lower-case letters').waitFor();
  await page.getByLabel('Policy id').fill('email-guardrail');
  await shot('1-new-policy');
  await page.getByRole('button', { name: 'Create draft' }).click();
  await page.getByRole('heading', { name: 'email-guardrail', level: 1 }).waitFor();
  await page.getByRole('status').filter({ hasText: /^Valid/ }).waitFor();

  // Describe it and declare the input.
  await page.getByLabel('Description').fill('Block email to outside domains');
  await page.getByRole('button', { name: 'Add field' }).click();
  await page.getByLabel('Name of field 1').fill('tool');
  await page.getByLabel('Name of field 1').blur();
  await page.getByRole('button', { name: 'Add field' }).click();
  await page.getByLabel('Name of field 2').fill('recipientDomain');
  await page.getByLabel('Name of field 2').blur();
  await page.getByLabel('tool is required').check();

  // Live validation: a broken condition is reported next to its rule.
  // A new rule opens in the condition builder; the expression is one click away.
  await page.getByLabel('With no conditions, this rule').waitFor();
  await page.getByRole('button', { name: 'Write as an expression' }).click();
  const cond = page.getByLabel('When (condition)');
  await cond.fill('input.tool == ');
  await page.getByRole('status').filter({ hasText: /error/ }).waitFor();
  await page.locator('.rule .issues li.error').first().waitFor();
  assert.ok(await page.getByRole('button', { name: /publish/i }).isDisabled(), 'publishing is blocked while there are errors');
  await shot('2-live-validation');
  await cond.fill('input.tool == "send_email" && input.recipientDomain != "example.org"');
  // The same condition, shown by the builder.
  await page.getByRole('button', { name: 'Use the builder' }).click();
  assert.equal(await page.getByLabel('Condition 1: field').inputValue(), 'tool');
  assert.equal(await page.getByLabel('Condition 2: comparison').inputValue(), '!=');
  assert.equal(await page.getByLabel('Condition 2: value').inputValue(), 'example.org');
  await page.getByLabel('Rule id').fill('block-external-email');
  await page.getByLabel('Reason', { exact: true }).fill('External email is not allowed');
  await page.getByRole('status').filter({ hasText: /^Valid/ }).waitFor();

  // The raw view shows the same document.
  await page.getByRole('tab', { name: 'Raw JSON' }).click();
  const raw = JSON.parse(await page.getByLabel('Document (JSON)').inputValue());
  assert.equal(raw.body.rules[0].id, 'block-external-email');
  assert.deepEqual(raw.inputSchema.required, ['tool']);
  assert.equal(raw.default.outcome, 'ALLOW');

  // Test console, before saving.
  await page.getByRole('tab', { name: 'Test' }).click();
  await page.getByLabel('Input').fill('{"tool": "send_email", "recipientDomain": "external.com"}');
  await page.getByRole('button', { name: 'Run' }).click();
  await page.locator('.output .outcome').filter({ hasText: '"DENY"' }).waitFor();
  await page.locator('.output p').filter({ hasText: 'External email is not allowed' }).waitFor();
  await shot('3-test-run');
  await page.getByLabel('Input').fill('{"tool": "search"}');
  await page.getByRole('button', { name: 'Run' }).click();
  await page.locator('.output .outcome').filter({ hasText: '"ALLOW"' }).waitFor();
  await page.locator('.output').getByText('default applied').waitFor();
  // An invalid input fails closed and says why.
  await page.getByLabel('Input').fill('{"tool": 42}');
  await page.getByRole('button', { name: 'Run' }).click();
  await page.locator('.output').getByText('failure setting applied').waitFor();
  await page.locator('.output p').filter({ hasText: 'INVALID_INPUT' }).waitFor();

  // Save and publish, then the history shows version 1.
  await page.getByRole('button', { name: 'Save and publish' }).click();
  await page.getByText(/Published version 1\./).waitFor();
  await page.getByRole('tab', { name: 'History' }).click();
  await page.getByRole('cell', { name: 'v1', exact: true }).waitFor();
  await page.getByRole('button', { name: 'View' }).click();
  await page.getByRole('heading', { name: 'Version 1' }).waitFor();
  await page.locator('.policy-list').getByText('v1').waitFor();
  await shot('4-history');

  // What the runtime will pull contains exactly what was authored.
  const version = await (await fetch(`${base}/v1/policies/email-guardrail/versions/1`, { headers: { Authorization: `Bearer ${token}` } })).json();
  assert.equal(version.document.version, 1);
  assert.equal(version.document.body.rules[0].when, 'input.tool == "send_email" && input.recipientDomain != "example.org"');
  const bundle = await fetch(`${base}/v1/bundles/latest`);
  assert.equal(bundle.status, 200);
  assert.equal(bundle.headers.get('x-bundle-hash'), version.bundle);

  // Editing again starts a draft from version 1 and publishes version 2.
  await page.getByRole('tab', { name: 'Edit' }).click();
  await page.getByLabel('Reason', { exact: true }).fill('Email outside the company is blocked');
  await page.getByRole('button', { name: 'Save draft' }).click();
  await page.getByText('Draft saved.').waitFor();
  await page.getByText(/Draft, revision 1, based on version 1/).waitFor();
  await page.getByRole('button', { name: 'Publish', exact: true }).click();
  await page.getByText(/Published version 2\./).waitFor();

  // Search finds it; a reload keeps the session and the route.
  await page.getByLabel('Search policies').fill('outside');
  await page.locator('.policy-list').getByText('email-guardrail').waitFor();
  await page.getByLabel('Search policies').fill('nothing-like-this');
  await page.getByText('No policy matches that search.').waitFor();
  await page.reload();
  await page.getByRole('heading', { name: 'email-guardrail', level: 1 }).waitFor();

  // A run is kept as a saved test case, and the saved cases run on demand.
  await page.getByRole('tab', { name: 'Test' }).click();
  await page.getByText('None yet. Run the policy above').waitFor();
  await page.getByLabel('Input').fill('{"tool": "send_email", "recipientDomain": "external.com"}');
  await page.getByRole('button', { name: 'Run', exact: true }).click();
  await page.locator('.output .outcome').filter({ hasText: '"DENY"' }).waitFor();
  await page.getByLabel('Keep this result as a test case').fill('external email is denied');
  await page.getByRole('button', { name: 'Save test case' }).click();
  await page.getByRole('cell', { name: 'external email is denied', exact: true }).waitFor();
  await page.getByRole('button', { name: 'Run saved test cases' }).click();
  await page.getByText('All 1 passed').waitFor();
  await shot('5-saved-tests');

  // A change that breaks the saved case is not published.
  await page.getByRole('tab', { name: 'Edit' }).click();
  await page.getByRole('button', { name: 'Write as an expression' }).click();
  await page.getByLabel('When (condition)').fill('false');
  await page.getByRole('button', { name: 'Save and publish' }).click();
  await page.getByText(/Not published, and nothing changed: 1 of 1 saved test case failed: external email is denied/).waitFor();
  const versions = await (await fetch(`${base}/v1/policies/email-guardrail/versions`, { headers: { Authorization: `Bearer ${token}` } })).json();
  assert.equal(versions.versions.length, 2, 'a refused publish adds no version');

  // The history compares a version with the draft, and restores one.
  await page.getByRole('tab', { name: 'History' }).click();
  await page.getByRole('button', { name: 'Compare version 2 with the current policy' }).click();
  await page.getByRole('heading', { name: 'Changes from version 2 to the draft' }).waitFor();
  await page.getByRole('cell', { name: '/body/rules/block-external-email/when' }).waitFor();
  await shot('6-compare');
  await page.getByRole('button', { name: 'Restore version 1 as the draft' }).click();
  await page.getByText(/Version 1 is now the draft\./).waitFor();
  await page.getByRole('button', { name: 'Publish', exact: true }).click();
  await page.getByText(/Published version 3\./).waitFor();
  const v3 = await (await fetch(`${base}/v1/policies/email-guardrail/versions/3`, { headers: { Authorization: `Bearer ${token}` } })).json();
  assert.equal(v3.document.body.rules[0].then.reason, 'External email is not allowed', 'version 3 has the content of version 1');

  // Authoring without writing an expression (FR-2.9, FR-2.10): the builder
  // makes the conditions, and analysis reports what is wrong before publish.
  await page.getByRole('link', { name: /Policy Manager/ }).click();
  await page.getByRole('button', { name: 'New policy' }).first().click();
  await page.getByRole('radio', { name: /Guardrail/ }).check();
  await page.getByLabel('Policy id').fill('tool-access');
  await page.getByRole('button', { name: 'Create draft' }).click();
  await page.getByRole('heading', { name: 'tool-access', level: 1 }).waitFor();
  await page.getByRole('button', { name: 'Add field' }).click();
  await page.getByLabel('Name of field 1').fill('tool');
  await page.getByLabel('Name of field 1').blur();
  await page.getByRole('button', { name: 'Add condition' }).click();
  await page.getByLabel('Condition 1: value').fill('delete_all');
  await page.getByRole('button', { name: 'Add rule' }).click();
  const second = page.locator('fieldset.rule').nth(1);
  await second.getByRole('button', { name: 'Add condition' }).click();
  await second.getByLabel('Condition 1: value').fill('delete_all');
  // Under deny-overrides both rules are read, so nothing is wrong yet; when
  // the first match decides, the second rule can never be reached.
  await page.getByRole('status').filter({ hasText: /^Valid$/ }).waitFor();
  await page.getByLabel('When several rules match').selectOption('first-match');
  await page.getByRole('status').filter({ hasText: 'Valid, with 1 warning to review before publishing' }).waitFor();
  await page.getByRole('heading', { name: 'To review before publishing' }).waitFor();
  await page.locator('fieldset.rule.has-warning .issues li').filter({ hasText: /never/i }).first().waitFor();
  await shot('8-unreachable-rule');
  let check = await (await fetch(`${base}/v1/validate`, { method: 'POST', headers: { Authorization: `Bearer ${token}`, 'Content-Type': 'application/json' }, body: JSON.stringify({ document: JSON.parse(await rawDocument()) }) })).json();
  assert.deepEqual(check.issues.map(i => i.code), ['UNREACHABLE_RULE']);
  assert.equal(JSON.parse(await rawDocument()).body.rules[1].when, 'input.tool == "delete_all"');

  // The same policy as a decision table, edited cell by cell.
  await page.getByRole('tab', { name: 'Edit' }).click();
  await page.getByRole('button', { name: 'Use a decision table instead' }).click();
  await page.getByRole('heading', { name: 'Decision table' }).waitFor();
  await page.getByLabel('Row 1, tool: comparison').selectOption('==');
  await page.getByLabel('Row 1, tool: value').fill('search');
  await page.getByLabel('Row 1: outcome').selectOption('ALLOW');
  await page.getByRole('button', { name: 'Add row' }).click();
  await page.getByLabel('Row 2, tool: comparison').selectOption('in');
  await page.getByLabel('Row 2, tool: value').fill('search, send_email');
  await page.getByLabel('Row 2: outcome').selectOption('ALLOW');
  await page.getByRole('status').filter({ hasText: 'Valid, with 1 warning to review before publishing' }).waitFor();
  await page.locator('tr.has-warning').waitFor();
  await shot('9-table-overlap');
  check = await (await fetch(`${base}/v1/validate`, { method: 'POST', headers: { Authorization: `Bearer ${token}`, 'Content-Type': 'application/json' }, body: JSON.stringify({ document: JSON.parse(await rawDocument()) }) })).json();
  assert.deepEqual(check.issues.map(i => i.code), ['OVERLAP']);
  // Publishing with a warning asks first.
  await page.getByRole('tab', { name: 'Edit' }).click();
  const asked = [];
  const note = d => asked.push(d.message());
  page.on('dialog', note);
  await page.getByRole('button', { name: 'Save and publish' }).click();
  await page.getByText(/Published version 1\./).waitFor();
  page.off('dialog', note);
  assert.match(asked.join('\n'), /^Publish with this warning\?/);
  // Fixing the row clears the warning; nothing was typed as an expression.
  await page.getByLabel('Row 2, tool: comparison').selectOption('==');
  await page.getByLabel('Row 2, tool: value').fill('send_email');
  await page.getByLabel('Row 2: outcome').selectOption('DENY');
  await page.getByLabel('Row 2: reason').fill('Email is not allowed from this agent');
  await page.getByRole('status').filter({ hasText: /^Valid$/ }).waitFor();
  await page.getByRole('button', { name: 'Save and publish' }).click();
  await page.getByText(/Published version 2\./).waitFor();
  const table = await (await fetch(`${base}/v1/policies/tool-access/versions/2`, { headers: { Authorization: `Bearer ${token}` } })).json();
  assert.equal(table.document.body.kind, 'table');
  assert.deepEqual(table.document.body.rows.map(r => r.when), [{ tool: 'input.tool == "search"' }, { tool: 'input.tool == "send_email"' }]);
  const decided = await (await fetch(`${base}/v1/test-run`, { method: 'POST', headers: { Authorization: `Bearer ${token}`, 'Content-Type': 'application/json' }, body: JSON.stringify({ document: table.document, input: { tool: 'send_email' } }) })).json();
  assert.equal(decided.output.outcome, 'DENY');

  // Shadow mode (FR-4.9): the next version is published to be logged
  // only, and the UI says which version keeps answering.
  await page.getByLabel('Mode').selectOption('shadow');
  await page.getByText('its result goes to the decision log only').waitFor();
  await page.getByLabel('Row 1: outcome').selectOption('DENY');
  await page.getByRole('status').filter({ hasText: /^Valid/ }).waitFor();
  await page.getByRole('button', { name: 'Save and publish' }).click();
  await page.getByText(/Published version 3\./).waitFor();
  await page.getByRole('tab', { name: 'History' }).click();
  await page.getByRole('row', { name: /^v3/ }).getByText('logged only, v2 answers').waitFor();
  await page.getByRole('row', { name: /^v2/ }).getByText('answers callers').waitFor();
  await page.getByRole('link', { name: /tool-access/ }).getByText('shadow').waitFor();
  await page.getByText('Published version 3 in shadow mode').waitFor();
  await shot('10-shadow-version');
  const summary = await (await fetch(`${base}/v1/policies/tool-access`, { headers: { Authorization: `Bearer ${token}` } })).json();
  assert.deepEqual(summary.deployed, [{ environment: 'default', version: 3, mode: 'shadow', answering: 2 }]);

  // The decision explorer (FR-2.16) before any runtime sent a record.
  await page.getByRole('link', { name: 'Decisions' }).click();
  await page.getByText('No decision has arrived yet.').waitFor();

  // The fleet view (FR-2.12): empty at first, then a real Verdict that
  // listens for notifications, and an instance that reports a problem.
  await page.getByRole('link', { name: 'Runtimes' }).click();
  await page.getByText('No runtime has asked for a bundle yet.').waitFor();
  const verdictBin = join(dir, 'verdict');
  execFileSync('go', ['build', '-o', verdictBin, './verdict/cmd/verdict'], { cwd: repo, stdio: 'inherit' });
  verdict = spawn(verdictBin, [], {
    env: {
      PATH: process.env.PATH, PM_VERDICT_SYNC_URL: `${base}/v1/bundles/latest`, PM_VERDICT_SYNC_PUSH_ENABLED: 'true', PM_VERDICT_SYNC_REPORT_INSTANCE_ID: 'verdict-ui-e2e',
      PM_VERDICT_SYNC_INTERVAL: '1s', PM_VERDICT_INTERFACES_HTTP_LISTEN: `127.0.0.1:${port + 1000}`, PM_VERDICT_INTERFACES_MANAGEMENT_LISTEN: `127.0.0.1:${port + 2000}`,
      PM_VERDICT_LOG_LEVEL: 'error', PM_VERDICT_DECISION_LOG_SINK: 'discard', PM_VERDICT_DECISION_LOG_SHIP_ENABLED: 'true', PM_VERDICT_DECISION_LOG_SHIP_INTERVAL: '200ms',
    },
    stdio: ['ignore', 'inherit', 'inherit'],
  });
  const row = page.getByRole('row', { name: /verdict-ui-e2e/ });
  await row.getByText('Up to date').waitFor({ timeout: 15000 });
  await row.getByText('Listening').waitFor({ timeout: 15000 });
  await fetch(`${base}/v1/bundles/latest`, { headers: { 'X-Verdict-Instance': 'verdict-broken', 'X-Verdict-Interval': '10', 'X-Verdict-Error': 'the bundle is not signed, and this Verdict accepts only signed bundles' } });
  const broken = page.getByRole('row', { name: /verdict-broken/ });
  await broken.getByText('Sync failing').waitFor({ timeout: 15000 });
  await broken.getByText('the bundle is not signed').waitFor();
  await page.getByText('2 runtimes. 1 sync failing.').waitFor();
  await shot('7-fleet');
  // The decision explorer (FR-2.16, FR-5.4): the runtime answers four
  // requests and ships its records; tool-access also has a shadow version,
  // so each of its two requests leaves a second record.
  const decide = async (policy, input) => {
    const r = await fetch(`http://127.0.0.1:${port + 1000}/v1/decide`, { method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify({ policy, input }) });
    assert.equal(r.status, 200, `decide ${policy}`);
    return (await r.json()).outcome;
  };
  assert.equal(await decide('tool-access', { tool: 'search' }), 'ALLOW');
  assert.equal(await decide('tool-access', { tool: 'send_email' }), 'DENY');
  assert.equal(await decide('email-guardrail', { tool: 'send_email', recipientDomain: 'external.com' }), 'DENY');
  assert.equal(await decide('email-guardrail', { tool: 'send_email', recipientDomain: 'example.org' }), 'ALLOW');
  await page.getByRole('link', { name: 'Decisions' }).click();
  const apply = page.getByRole('button', { name: 'Apply filters' });
  for (let i = 0; i < 50 && !(await page.getByText('6 decisions.').isVisible()); i++) { await page.waitForTimeout(200); await apply.click(); }
  await page.getByText('6 decisions.').waitFor();
  // By policy.
  await page.getByLabel('Policy').selectOption('tool-access');
  await apply.click();
  await page.getByText('4 decisions.').waitFor();
  // The shadow result that differs from what the caller got, with its trace.
  await page.getByLabel('Show').selectOption('differs');
  await apply.click();
  await page.getByText('1 decision.').waitFor();
  await page.getByText('Shadow result, differs from the answer').waitFor();
  await page.getByRole('button', { name: /Trace of the decision of tool-access/ }).click();
  const decision = page.getByRole('region', { name: 'Decision' });
  await decision.getByText('This is what a shadow version said. The caller did not receive it.').waitFor();
  await decision.getByText('Version 2 answered').waitFor();
  await decision.getByText('"tool": "search"').first().waitFor();
  await decision.getByText('Trace: rules in the order they were evaluated').waitFor();
  await decision.getByText('by verdict-ui-e2e').waitFor();
  await shot('15-decisions');
  // By outcome, among what callers received.
  await page.getByLabel('Policy').selectOption('');
  await page.getByLabel('Show').selectOption('answers');
  await page.getByLabel('Outcome').fill('DENY');
  await apply.click();
  await page.getByText('2 decisions.').waitFor();
  assert.equal(await page.locator('table.decisions tbody tr').count(), 2);
  // By time: nothing was decided before today.
  await page.getByLabel('Until').fill('2020-01-01T00:00');
  await apply.click();
  await page.getByText('No decision matches these filters.').waitFor();
  await page.getByLabel('Until').fill('');
  await page.getByLabel('From').fill('2020-01-01T00:00');
  await apply.click();
  await page.getByText('2 decisions.').waitFor();
  // An override (FR-5.6): a person decided otherwise than tool-access did.
  await page.getByRole('button', { name: /Trace of the decision of tool-access/ }).click();
  await decision.getByText(/The answer came from rule/).waitFor();
  await decision.getByRole('button', { name: 'Record an override' }).click();
  await decision.getByRole('button', { name: 'Save the record' }).click();
  await decision.getByText('Say why the person decided otherwise.').waitFor();
  await decision.getByLabel('What the person decided (optional)').fill('ALLOW');
  await decision.getByLabel('Why').fill('Approved by the team lead');
  await decision.getByRole('button', { name: 'Save the record' }).click();
  await decision.getByText('A person decided otherwise').waitFor();
  await decision.getByText('Approved by the team lead').waitFor();
  await shot('17-override');

  // What if (FR-5.5): the recorded decisions of tool-access replayed
  // against its shadow version, which denies the search the runtime allowed.
  await page.getByRole('link', { name: /Policy Manager/ }).click();
  await page.getByRole('link', { name: /tool-access/ }).click();
  await page.getByRole('tab', { name: 'Test' }).click();
  await page.getByLabel('Replay against').selectOption({ label: 'Version 3 (shadow)' });
  await page.getByRole('button', { name: 'Replay recorded decisions' }).click();
  await page.getByText('1 of 2 answers would change.').waitFor();
  const changes = page.getByRole('list', { name: 'Changes by answer' });
  await changes.getByText('ALLOW').waitFor();
  const changed = page.getByRole('row', { name: /"tool":"search"/ });
  await changed.getByText('version 2').waitFor();
  await changed.getByText('"DENY"').waitFor();
  await shot('16-what-if');
  await page.getByLabel('Replay against').selectOption({ label: 'Version 2' });
  await page.getByRole('button', { name: 'Replay recorded decisions' }).click();
  await page.getByText('No answer would change.').waitFor();
  await page.getByLabel('Replay against').selectOption({ label: 'What is in the editor now' });
  await page.getByRole('button', { name: 'Replay recorded decisions' }).click();
  await page.getByText('1 of 2 answers would change.').waitFor();

  // Feedback analytics (FR-5.6): what the rules of tool-access did, where
  // its shadow version disagreed, and the override. The policy stays as
  // it is.
  const versionsBefore = await (await fetch(`${base}/v1/policies/tool-access/versions`, { headers: { Authorization: `Bearer ${token}` } })).text();
  await page.getByRole('tab', { name: 'Analytics' }).click();
  await page.getByText('2 decisions', { exact: true }).waitFor();
  const ruleRows = page.locator('table.analytics tbody tr');
  assert.ok(await ruleRows.count() >= 2, 'the rules of the policy are listed');
  assert.equal(await ruleRows.filter({ hasText: '50% of the decisions' }).count(), 2, 'each of the two decisions was decided by one rule');
  await page.getByText('Version 3 said something else than the caller got in 1 of 2 decisions.').waitFor();
  await page.getByRole('list', { name: 'Disagreements by answer' }).getByText('ALLOW').waitFor();
  const overridden = page.getByRole('row', { name: /Approved by the team lead/ });
  await overridden.getByText('"ALLOW"').waitFor();
  await overridden.getByText('"DENY"').waitFor();
  await shot('18-analytics');
  await page.getByLabel('Decisions of').selectOption({ label: 'Version 1' });
  await page.getByText('No decision of this policy is recorded for this period.').waitFor();
  assert.equal(await (await fetch(`${base}/v1/policies/tool-access/versions`, { headers: { Authorization: `Bearer ${token}` } })).text(), versionsBefore, 'analytics changed the policy');

  // Back to the policies.
  await page.getByRole('link', { name: /Policy Manager/ }).click();
  await page.getByRole('link', { name: /email-guardrail/ }).waitFor();
  await page.getByRole('link', { name: /tool-access/ }).waitFor();

  assert.deepEqual(problems, [], 'the page logged errors');
  console.log('UI e2e passed: a policy was created, tested, published, guarded by a saved test case, compared and restored using only the UI, a rule and a decision table were built without writing an expression and their warnings shown before publish, a version was published in shadow mode next to the one that answers, the fleet view showed the runtimes, and the decisions of a runtime were found by policy, outcome and time with the trace of one replayed against a shadow version, and an override was recorded and shown in the analytics of the policy');
} catch (e) {
  failed = true;
  console.error(e);
} finally {
  if (browser) await browser.close();
  if (verdict) verdict.kill('SIGTERM');
  studio.kill('SIGTERM');
}
process.exit(failed ? 1 : 0);
