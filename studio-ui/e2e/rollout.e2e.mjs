// Browser test of gradual rollout and rollback (FR-3.6, ADR-027): a change
// reaches a share of the runtimes, the share is raised and the change is
// taken back, each in one step on the Runtimes page. It builds and starts
// the real Studio binary with an in-memory Registry; the runtimes are
// requests to the bundle endpoint that say who they are.
import { spawn, execFileSync } from 'node:child_process';
import { createHash } from 'node:crypto';
import { mkdtempSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { fileURLToPath } from 'node:url';
import assert from 'node:assert/strict';
import { createRequire } from 'node:module';

const { chromium } = createRequire(import.meta.url)('playwright');

const repo = fileURLToPath(new URL('../..', import.meta.url));
const dir = mkdtempSync(join(tmpdir(), 'studio-ui-rollout-'));
const bin = join(dir, 'studio');
const port = 21000 + Math.floor(Math.random() * 1000);
const token = 'ui-e2e-token-0123456789abcdef';
const base = `http://127.0.0.1:${port}`;
const shots = process.env.SCREENSHOT_DIR;

execFileSync('go', ['build', '-o', bin, './studio-api/cmd/studio'], { cwd: repo, stdio: 'inherit' });
const studio = spawn(bin, [], {
  env: { PATH: process.env.PATH, PM_STUDIO_REGISTRY_STORE: 'memory', PM_STUDIO_AUTH_TOKEN: token, PM_STUDIO_INTERFACES_LISTEN: `127.0.0.1:${port}`, PM_STUDIO_LOG_LEVEL: 'warn', PM_STUDIO_DISTRIBUTION_ROLLOUT_INITIAL_SHARE: 'default=25' },
  stdio: ['ignore', 'inherit', 'inherit'],
});

async function waitUp() {
  for (let i = 0; i < 100; i++) {
    try { if ((await fetch(`${base}/healthz`)).ok) return; } catch { /* not yet */ }
    await new Promise(r => setTimeout(r, 100));
  }
  throw new Error('Studio did not start');
}

// The bucket Studio puts an instance in: the first four bytes of the
// SHA-256 of its id, modulo 100.
const bucket = id => createHash('sha256').update(id).digest().readUInt32BE(0) % 100;
const instanceIn = (from, to) => { for (let i = 0; ; i++) { const id = `verdict-${i}`; const b = bucket(id); if (b >= from && b < to) return id; } };
const runtimes = [instanceIn(0, 25), instanceIn(25, 50), instanceIn(50, 75), instanceIn(75, 100)];
// poll asks for the bundle as each runtime, then asks once more so that
// Studio hears which bundle the runtime has now, and returns the hashes.
const has = {};
const poll = async () => {
  const got = [];
  for (const id of [...runtimes, ...runtimes]) {
    const r = await fetch(`${base}/v1/bundles/latest`, { headers: { 'X-Verdict-Instance': id, 'X-Verdict-Interval': '600', ...(has[id] ? { 'X-Verdict-Bundle': has[id] } : {}) } });
    assert.equal(r.status, 200, `bundle for ${id}`);
    has[id] = r.headers.get('x-bundle-hash');
    await r.arrayBuffer();
    got.push(has[id]);
  }
  assert.deepEqual(got.slice(runtimes.length), got.slice(0, runtimes.length), 'a second request gets the same bundle');
  return got.slice(runtimes.length);
};
const distinct = list => new Set(list).size;

let browser;
let failed = false;
try {
  await waitUp();
  browser = await chromium.launch();
  const page = await browser.newPage({ viewport: { width: 1280, height: 900 } });
  const problems = [];
  page.on('pageerror', e => problems.push(`page error: ${e.message}`));
  page.on('console', m => { if (m.type() === 'error' && !m.text().includes('401')) problems.push(`console: ${m.text()}`); });
  const asked = [];
  page.on('dialog', d => { asked.push(d.message()); d.accept(); });
  const shot = async name => { if (shots) await page.screenshot({ path: join(shots, `${name}.png`), fullPage: true }); };

  await page.goto(base);
  await page.getByLabel('Access token').fill(token);
  await page.getByRole('button', { name: 'Sign in' }).click();
  await page.getByText('No policies yet').waitFor();

  // Version 1: the first bundle of the environment goes to everyone.
  await page.getByRole('button', { name: 'New policy' }).first().click();
  await page.getByRole('radio', { name: /Guardrail/ }).check();
  await page.getByLabel('Policy id').fill('email-guardrail');
  await page.getByRole('button', { name: 'Create draft' }).click();
  await page.getByRole('status').filter({ hasText: /^Valid/ }).waitFor();
  await page.getByRole('button', { name: /^(Save and publish|Publish)$/ }).click();
  await page.getByText(/Published version 1\. Runtimes pick up bundle/).waitFor();
  const first = await poll();
  assert.equal(distinct(first), 1, 'the first bundle reaches every runtime');

  // Version 2 starts a rollout, and the notice says so.
  await page.getByLabel('Description').fill('Second release');
  await page.getByRole('button', { name: 'Save draft' }).click();
  await page.getByText('Draft saved.').waitFor();
  await page.getByRole('button', { name: 'Publish', exact: true }).click();
  await page.getByText(/Published version 2\. It is being rolled out: 25 percent of the runtimes of default get it/).waitFor();
  const second = await poll();
  assert.notEqual(second[0], first[0], 'the runtime in the share gets the new bundle');
  assert.deepEqual(second.slice(1), first.slice(1), 'the others keep the bundle from before');

  // The Runtimes page shows the rollout and who is on which side.
  await page.getByRole('link', { name: 'Runtimes' }).click();
  const rollout = page.getByRole('region', { name: 'Rollout' });
  await rollout.getByText('25 percent', { exact: true }).waitFor();
  await rollout.getByText('1 is in the share and 3 are not').waitFor();
  await page.getByText('4 runtimes. All are up to date.').waitFor({ timeout: 15000 });
  await page.getByRole('row', { name: new RegExp(runtimes[0]) }).getByText('in the rollout share', { exact: true }).waitFor();
  await page.getByRole('row', { name: new RegExp(runtimes[3]) }).getByText('outside the rollout share').waitFor();
  await shot('17-rollout');

  // One step raises the share.
  await rollout.getByRole('button', { name: 'Raise to 50 percent' }).click();
  await rollout.getByText('50 percent of the runtimes of default now get the new bundle.').waitFor();
  await rollout.getByText('2 are in the share and 2 are not').waitFor();
  assert.match(asked.at(-1), /cannot be lowered again/);
  const third = await poll();
  assert.deepEqual(third, [second[0], second[0], first[0], first[0]], 'half the runtimes have the new bundle');

  // One step takes the change back: every runtime gets one bundle, which
  // is neither of the two.
  await rollout.getByRole('button', { name: 'Roll back' }).click();
  await rollout.getByText(/default is rolled back\. Every runtime gets bundle/).waitFor();
  await rollout.getByText('No rollout in progress. The next change to default first reaches 25 percent of its runtimes.').waitFor();
  assert.match(asked.at(-1), /the 50 percent that have the change included/);
  const fourth = await poll();
  assert.equal(distinct(fourth), 1, 'after a rollback every runtime gets the same bundle');
  assert.ok(fourth[0] !== first[0] && fourth[0] !== second[0], 'the bundle of a rollback is a new one');
  await page.getByText('4 runtimes. All are up to date.').waitFor({ timeout: 15000 });

  // The policy shows version 1 as the active one again.
  await page.getByRole('link', { name: /Policy Manager/ }).click();
  await page.getByRole('link', { name: /email-guardrail/ }).click();
  await page.getByRole('tab', { name: 'History' }).click();
  const active = await page.evaluate(async () => (await (await fetch('/v1/policies/email-guardrail', { headers: { Authorization: `Bearer ${sessionStorage.getItem('pm.studio.token')}` } })).json()).deployed);
  assert.deepEqual(active.map(d => d.version), [1], 'version 1 is active again');
  await page.getByText('Published version 2, for 25 percent of the runtimes at first').waitFor();

  // Version 3 is rolled out too, and given to all in one step.
  await page.getByRole('tab', { name: 'Edit' }).click();
  await page.getByLabel('Description').fill('Third release');
  await page.getByRole('button', { name: 'Save draft' }).click();
  await page.getByText('Draft saved.').waitFor();
  await page.getByRole('button', { name: 'Publish', exact: true }).click();
  await page.getByText(/Published version 3\. It is being rolled out/).waitFor();
  await page.getByRole('link', { name: 'Runtimes' }).click();
  await rollout.getByRole('button', { name: 'Give to all' }).click();
  await rollout.getByText('The rollout in default is complete: every runtime gets the bundle.').waitFor();
  assert.equal(distinct(await poll()), 1, 'after the rollout every runtime has the bundle');

  assert.deepEqual(problems, [], 'the page logged errors');
  console.log('Rollout e2e passed: a publish reached a quarter of the runtimes, the share was raised and the change rolled back in one step each, and the next change was given to all');
} catch (e) {
  failed = true;
  console.error(e);
} finally {
  if (browser) await browser.close();
  studio.kill('SIGTERM');
}
process.exit(failed ? 1 : 0);
