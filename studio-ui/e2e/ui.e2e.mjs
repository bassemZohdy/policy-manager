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
  env: { PATH: process.env.PATH, PM_STUDIO_REGISTRY_STORE: 'memory', PM_STUDIO_AUTH_TOKEN: token, PM_STUDIO_INTERFACES_LISTEN: `127.0.0.1:${port}`, PM_STUDIO_LOG_LEVEL: 'warn', PM_STUDIO_DISTRIBUTION_PUSH_SSE_ENABLED: 'true' },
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
  const cond = page.getByLabel('When (condition)');
  await cond.fill('input.tool == ');
  await page.getByRole('status').filter({ hasText: /error/ }).waitFor();
  await page.locator('.rule .issues li.error').first().waitFor();
  assert.ok(await page.getByRole('button', { name: /publish/i }).isDisabled(), 'publishing is blocked while there are errors');
  await shot('2-live-validation');
  await cond.fill('input.tool == "send_email" && input.recipientDomain != "example.org"');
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
      PM_VERDICT_LOG_LEVEL: 'error', PM_VERDICT_DECISION_LOG_SINK: 'discard',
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
  // Back to the policies.
  await page.getByRole('link', { name: /Policy Manager/ }).click();
  await page.getByRole('link', { name: /email-guardrail/ }).waitFor();

  assert.deepEqual(problems, [], 'the page logged errors');
  console.log('UI e2e passed: a policy was created, tested, published, guarded by a saved test case, compared and restored using only the UI, and the fleet view showed the runtimes');
} catch (e) {
  failed = true;
  console.error(e);
} finally {
  if (browser) await browser.close();
  if (verdict) verdict.kill('SIGTERM');
  studio.kill('SIGTERM');
}
process.exit(failed ? 1 : 0);
