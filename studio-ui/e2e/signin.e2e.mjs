// Browser test of sign-in with an identity provider and of the roles
// (FEAT-005.7, FR-2.14): the authorization code flow with PKCE against a
// small provider that runs inside this script, then what an author, a
// publisher, a reviewer and a user without a role see.
//   npm run e2e            (needs Go and Playwright's Chromium)
import { spawn, execFileSync } from 'node:child_process';
import { createHash, generateKeyPairSync, randomBytes, sign } from 'node:crypto';
import { createServer } from 'node:http';
import { mkdtempSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { fileURLToPath } from 'node:url';
import assert from 'node:assert/strict';
import { createRequire } from 'node:module';

const { chromium } = createRequire(import.meta.url)('playwright');

const repo = fileURLToPath(new URL('../..', import.meta.url));
const dir = mkdtempSync(join(tmpdir(), 'studio-ui-signin-'));
const bin = join(dir, 'studio');
const port = 19000 + Math.floor(Math.random() * 500);
const idpPort = port + 500;
const base = `http://127.0.0.1:${port}`;
const issuer = `http://127.0.0.1:${idpPort}`;
const clientId = 'policy-studio';
const shots = process.env.SCREENSHOT_DIR;

// ---- the identity provider -------------------------------------------
const users = { dana: ['author'], sam: ['publisher'], rae: ['reviewer'], nobody: [], sec: ['author@security', 'publisher@security'], pia: ['author@pricing', 'publisher@pricing'], rex: ['reviewer@pricing'] };
let nextUser = 'dana'; // who "types their password" at the next sign-in
const { publicKey, privateKey } = generateKeyPairSync('ec', { namedCurve: 'P-256' });
const b64 = v => Buffer.from(v).toString('base64url');
const idToken = (sub, nonce) => {
  const now = Math.floor(Date.now() / 1000);
  const head = b64(JSON.stringify({ alg: 'ES256', typ: 'JWT', kid: 'k1' }));
  const body = b64(JSON.stringify({ iss: issuer, aud: clientId, sub, nonce, roles: users[sub], iat: now, exp: now + 600 }));
  return `${head}.${body}.${sign('sha256', Buffer.from(`${head}.${body}`), { key: privateKey, dsaEncoding: 'ieee-p1363' }).toString('base64url')}`;
};
const codes = new Map();
const idp = createServer((req, res) => {
  const url = new URL(req.url, issuer);
  const json = (status, v) => { res.writeHead(status, { 'Content-Type': 'application/json' }); res.end(JSON.stringify(v)); };
  if (url.pathname === '/.well-known/openid-configuration') {
    return json(200, { issuer, jwks_uri: `${issuer}/keys`, authorization_endpoint: `${issuer}/authorize`, token_endpoint: `${issuer}/token` });
  }
  if (url.pathname === '/keys') return json(200, { keys: [{ ...publicKey.export({ format: 'jwk' }), kid: 'k1', use: 'sig', alg: 'ES256' }] });
  if (url.pathname === '/authorize') {
    const q = url.searchParams;
    assert.equal(q.get('response_type'), 'code');
    assert.equal(q.get('client_id'), clientId);
    assert.equal(q.get('code_challenge_method'), 'S256');
    assert.equal(q.get('scope'), 'openid profile');
    const back = new URL(q.get('redirect_uri'));
    back.searchParams.set('state', q.get('state'));
    if (nextUser === 'denied') {
      back.searchParams.set('error', 'access_denied');
    } else {
      const code = randomBytes(16).toString('hex');
      codes.set(code, { user: nextUser, challenge: q.get('code_challenge'), redirect: q.get('redirect_uri'), nonce: q.get('nonce') });
      back.searchParams.set('code', code);
    }
    res.writeHead(302, { Location: back.toString() });
    return res.end();
  }
  if (url.pathname === '/token' && req.method === 'POST') {
    let raw = '';
    req.on('data', c => { raw += c; });
    req.on('end', () => {
      const f = new URLSearchParams(raw);
      const grant = codes.get(f.get('code'));
      codes.delete(f.get('code'));
      const challenge = createHash('sha256').update(f.get('code_verifier') ?? '').digest('base64url');
      if (!grant || grant.challenge !== challenge || grant.redirect !== f.get('redirect_uri') || f.get('client_id') !== clientId) return json(400, { error: 'invalid_grant' });
      json(200, { id_token: idToken(grant.user, grant.nonce), token_type: 'Bearer' });
    });
    return undefined;
  }
  return json(404, {});
});
await new Promise(r => idp.listen(idpPort, '127.0.0.1', r));

// ---- Studio ------------------------------------------------------------
const namespacesFile = join(dir, 'namespaces.yaml');
writeFileSync(namespacesFile, 'namespaces:\n  - id: security\n    description: Guardrails of the security team\n    constraints: { defaultOutcome: [DENY], indeterminateOutcome: [DENY] }\n  - id: pricing\n    review: required\n');
execFileSync('go', ['build', '-o', bin, './studio-api/cmd/studio'], { cwd: repo, stdio: 'inherit' });
const studio = spawn(bin, [], {
  env: {
    PATH: process.env.PATH, PM_STUDIO_REGISTRY_STORE: 'memory', PM_STUDIO_INTERFACES_LISTEN: `127.0.0.1:${port}`, PM_STUDIO_LOG_LEVEL: 'error', PM_STUDIO_ENVIRONMENTS: 'dev,prod', PM_STUDIO_NAMESPACES_FILE: namespacesFile,
    PM_STUDIO_AUTH_MODE: 'oidc', PM_STUDIO_AUTH_OIDC_ISSUER: issuer, PM_STUDIO_AUTH_OIDC_AUDIENCE: clientId, PM_STUDIO_AUTH_OIDC_CLIENT_ID: clientId,
  },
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
let failed = false;
try {
  await waitUp();
  browser = await chromium.launch();
  const page = await browser.newPage({ viewport: { width: 1280, height: 900 } });
  const problems = [];
  page.on('pageerror', e => problems.push(`page error: ${e.message}`));
  page.on('console', m => { if (m.type() === 'error' && !m.text().includes('401')) problems.push(`console: ${m.text()}`); });
  page.on('dialog', d => d.accept());
  const shot = async name => { if (shots) await page.screenshot({ path: join(shots, `${name}.png`), fullPage: true }); };
  const signInAs = async user => {
    nextUser = user;
    await page.getByRole('button', { name: 'Sign in' }).click();
  };
  const signOut = async () => {
    await page.getByRole('button', { name: 'Sign out' }).click();
    await page.getByText("Sign in with your organisation's account.").waitFor();
  };

  // Nobody is signed in: the sign-in screen, and no token field.
  await page.goto(`${base}/policies/email-guardrail`);
  await page.getByText("Sign in with your organisation's account.").waitFor();
  assert.equal(await page.getByLabel('Access token').count(), 0, 'mode oidc has no token field');
  await shot('7-provider-sign-in');

  // The provider refuses: the reason is shown and nothing is signed in.
  await signInAs('denied');
  await page.getByText('The identity provider did not sign you in (access_denied).').waitFor();

  // An author signs in, lands where they wanted to go, and the code is
  // gone from the address bar.
  await signInAs('dana');
  await page.getByText('dana · author').waitFor();
  assert.equal(new URL(page.url()).search, '', 'the authorization code does not stay in the address bar');
  assert.equal(new URL(page.url()).pathname, '/policies/email-guardrail', 'the user returns to the page they opened');

  // The author writes a policy and cannot publish it.
  await page.getByRole('button', { name: 'New policy' }).first().click();
  await page.getByRole('radio', { name: /Guardrail/ }).check();
  await page.getByLabel('Policy id').fill('email-guardrail');
  await page.getByRole('button', { name: 'Create draft' }).click();
  await page.getByRole('heading', { name: 'email-guardrail', level: 1 }).waitFor();
  await page.getByRole('status').filter({ hasText: /^Valid/ }).waitFor();
  await page.getByLabel('Description').fill('Block email to outside domains');
  await page.getByRole('button', { name: 'Save draft' }).click();
  await page.getByText('Draft saved.').waitFor();
  assert.equal(await page.getByRole('button', { name: /Publish/ }).count(), 0, 'an author has no publish button');
  await page.getByRole('tab', { name: 'History' }).click();
  await page.getByText('Not published yet.').waitFor();
  assert.equal(await page.getByRole('heading', { name: 'Activity' }).count(), 0, 'an author does not see the audit log');
  await shot('8-author');

  // A publisher cannot write, and publishes what the author saved.
  await signOut();
  await signInAs('sam');
  await page.getByText('sam · publisher').waitFor();
  assert.equal(await page.getByRole('button', { name: 'New policy' }).count(), 0, 'a publisher has no new-policy button');
  await page.getByRole('link', { name: /email-guardrail/ }).click();
  await page.getByRole('heading', { name: 'email-guardrail', level: 1 }).waitFor();
  await page.getByText('Your role publishes drafts and cannot change them.').waitFor();
  assert.equal(await page.getByRole('button', { name: 'Save draft' }).count(), 0, 'a publisher has no save button');
  await page.getByRole('button', { name: 'Publish', exact: true }).click();
  await page.getByText('Published version 1. It is active in dev; promote it from the History tab to reach prod.').waitFor();

  // The publish reached dev only. The publisher promotes it to prod.
  assert.equal((await fetch(`${base}/v1/bundles/latest?environment=dev`)).status, 200, 'dev has a bundle after the publish');
  assert.equal((await fetch(`${base}/v1/bundles/latest?environment=prod`)).status, 404, 'prod has no bundle before a promotion');
  await page.getByRole('tab', { name: 'History' }).click();
  await page.getByRole('row').filter({ hasText: 'v1' }).getByRole('cell', { name: 'dev', exact: true }).waitFor();
  await page.getByRole('button', { name: 'Promote version 1 to prod' }).click();
  await page.getByText('Version 1 is active in prod.').waitFor();
  await page.getByRole('row').filter({ hasText: 'v1' }).getByRole('cell', { name: 'dev, prod', exact: true }).waitFor();
  assert.equal(await page.getByRole('button', { name: /Promote version/ }).count(), 0, 'nothing is left to promote');
  assert.equal((await fetch(`${base}/v1/bundles/latest?environment=prod`)).status, 200, 'prod has a bundle after the promotion');
  await shot('9-publisher');

  // A user without a Studio role is told so.
  await signOut();
  await signInAs('nobody');
  await page.getByRole('heading', { name: 'No access yet' }).waitFor();
  await page.getByText('nobody · no role').waitFor();
  await shot('10-no-role');

  // A reviewer reads the audit log, which names the people.
  await signOut();
  await signInAs('rae');
  await page.getByText('rae · reviewer').waitFor();
  await page.getByRole('link', { name: /email-guardrail/ }).click();
  await page.getByRole('tab', { name: 'History' }).click();
  await page.getByRole('heading', { name: 'Activity' }).waitFor();
  const row = what => page.getByRole('row').filter({ hasText: what });
  await row('Created the policy').getByRole('cell', { name: 'dana', exact: true }).waitFor();
  await row('Published version 1').getByRole('cell', { name: 'sam', exact: true }).waitFor();
  await row('Made version 1 active in prod').getByRole('cell', { name: 'sam', exact: true }).waitFor();
  assert.equal(await page.getByRole('button', { name: /Promote version/ }).count(), 0, 'a reviewer cannot promote');
  await shot('11-reviewer');

  // The API refuses what the UI leaves out: the reviewer's own token
  // cannot publish.
  const status = await page.evaluate(async () => {
    const r = await fetch('/v1/policies/email-guardrail/publish', { method: 'POST', headers: { Authorization: `Bearer ${sessionStorage.getItem('pm.studio.token')}`, 'Content-Type': 'application/json' }, body: '{}' });
    return r.status;
  });
  assert.equal(status, 403, 'the API enforces the roles');

  // Namespaces (FR-2.17, FR-7.8): a user whose roles are limited to the
  // security namespace sees only its policies, creates one there, and
  // cannot publish it until it meets what the namespace requires.
  await signOut();
  await signInAs('sec');
  await page.getByText('sec · author@security, publisher@security').waitFor();
  await page.getByText('No policies yet').waitFor();
  assert.equal(await page.getByRole('link', { name: /email-guardrail/ }).count(), 0, 'a policy outside the namespace is not listed');
  await page.getByRole('button', { name: 'New policy' }).first().click();
  await page.getByRole('radio', { name: /Guardrail/ }).check();
  await page.getByLabel('Policy id').fill('sec-guardrail');
  assert.deepEqual(await page.getByLabel('Namespace', { exact: true }).locator('option').allTextContents(), ['security: Guardrails of the security team'], 'only the namespace the user may write in is offered');
  await page.getByText('Policies of security need a default with the outcome DENY, and the outcome DENY when the policy cannot be evaluated.').waitFor();
  await page.getByRole('button', { name: 'Create draft' }).click();
  await page.getByRole('heading', { name: 'sec-guardrail', level: 1 }).waitFor();
  await page.getByRole('status').filter({ hasText: '1 error to fix before publishing' }).waitFor();
  await page.getByText("namespace security requires the default outcome DENY, and this policy's default is ALLOW").first().waitFor();
  assert.equal(await page.getByRole('button', { name: 'Publish', exact: true }).isDisabled(), true, 'a draft that breaks a namespace constraint cannot be published');
  assert.equal(await page.getByLabel('Namespace', { exact: true }).inputValue(), 'security');
  await shot('12-namespace-constraint');
  await page.getByLabel('Default outcome').selectOption('DENY');
  await page.getByRole('status').filter({ hasText: /^Valid/ }).waitFor();
  await page.getByRole('button', { name: 'Save and publish' }).click();
  await page.getByText(/Published version 1\./).waitFor();
  await page.getByRole('link', { name: /sec-guardrail/ }).getByText('security').waitFor();
  const outside = await page.evaluate(async () => (await fetch('/v1/policies/email-guardrail', { headers: { Authorization: `Bearer ${sessionStorage.getItem('pm.studio.token')}` } })).status);
  assert.equal(outside, 403, 'the API keeps a namespace role inside its namespace');

  // Review (FR-2.15): in the pricing namespace a publish waits for a
  // second person. The one who asks cannot approve; a reviewer does.
  await signOut();
  await signInAs('pia');
  await page.getByText('pia · author@pricing, publisher@pricing').waitFor();
  await page.getByRole('button', { name: 'New policy' }).first().click();
  await page.getByRole('radio', { name: /Guardrail/ }).check();
  await page.getByLabel('Policy id').fill('price-guardrail');
  await page.getByRole('button', { name: 'Create draft' }).click();
  await page.getByRole('heading', { name: 'price-guardrail', level: 1 }).waitFor();
  await page.getByRole('status').filter({ hasText: /^Valid/ }).waitFor();
  await page.getByRole('button', { name: 'Publish', exact: true }).click();
  await page.getByText('Review 1 asks to publish this draft.').waitFor();
  await page.getByRole('tab', { name: 'History' }).click();
  await page.getByText('Not published yet.').waitFor();
  await page.getByRole('row').filter({ hasText: 'Publish draft revision 1' }).getByText('Waiting for a second person').waitFor();
  assert.equal(await page.getByRole('button', { name: 'Approve review 1' }).count(), 0, 'the requester has no approve button');
  await shot('13-review-requested');
  await signOut();
  await signInAs('rex');
  await page.getByText('rex · reviewer@pricing').waitFor();
  await page.getByRole('link', { name: 'Reviews' }).click();
  await page.getByRole('row').filter({ hasText: 'price-guardrail' }).getByText('pia').waitFor();
  await shot('14-reviews');
  await page.getByRole('button', { name: 'Approve review 1' }).click();
  await page.getByText('Nothing is waiting for review.').waitFor();
  await page.getByRole('link', { name: /Policy Manager/ }).click();
  await page.getByRole('link', { name: /price-guardrail/ }).click();
  await page.getByRole('tab', { name: 'History' }).click();
  await page.getByRole('row').filter({ hasText: 'Publish draft revision 1 (version 1)' }).getByText('Approved by rex').waitFor();
  await page.getByRole('row', { name: /^v1/ }).waitFor();

  assert.deepEqual(problems.filter(p => !p.includes('403')), [], 'the page logged errors');
  console.log('UI sign-in e2e passed: sign-in through an identity provider, and what an author, a publisher, a reviewer and a user without a role can do, a promotion from dev to prod, and a role limited to a namespace whose constraint stopped a publish until the default was corrected, and a publish that waited for a reviewer');
} catch (e) {
  failed = true;
  console.error(e);
} finally {
  if (browser) await browser.close();
  studio.kill('SIGTERM');
  idp.close();
}
process.exit(failed ? 1 : 0);
