// Sign-in with an identity provider: the authorization code flow with
// PKCE (ADR-019). The browser only navigates to the provider and back;
// Studio redeems the code, so the provider needs no cross-origin setup.
import { api } from './api';
import type { Session, SignIn } from './api';

const KEY = 'pm.studio.signin';

interface Pending { verifier: string; state: string; nonce: string; returnTo: string }

function b64url(bytes: Uint8Array): string {
  let s = '';
  for (const b of bytes) s += String.fromCharCode(b);
  return btoa(s).replace(/\+/g, '-').replace(/\//g, '_').replace(/=+$/, '');
}

const random = (n: number) => b64url(crypto.getRandomValues(new Uint8Array(n)));
const redirectUri = () => `${location.origin}/`;

// startSignIn leaves the page for the provider's sign-in.
export async function startSignIn(signIn: SignIn): Promise<void> {
  if (!crypto.subtle) throw new Error('Signing in needs a secure connection. Open Studio over HTTPS.');
  const pending: Pending = { verifier: random(32), state: random(16), nonce: random(16), returnTo: location.pathname };
  const digest = await crypto.subtle.digest('SHA-256', new TextEncoder().encode(pending.verifier));
  sessionStorage.setItem(KEY, JSON.stringify(pending));
  const url = new URL(signIn.authorizationEndpoint);
  url.searchParams.set('response_type', 'code');
  url.searchParams.set('client_id', signIn.clientId);
  url.searchParams.set('redirect_uri', redirectUri());
  url.searchParams.set('scope', signIn.scopes);
  url.searchParams.set('state', pending.state);
  url.searchParams.set('nonce', pending.nonce);
  url.searchParams.set('code_challenge', b64url(new Uint8Array(digest)));
  url.searchParams.set('code_challenge_method', 'S256');
  location.assign(url.toString());
}

// returning reports whether this page load is the provider sending the
// user back.
export function returning(): boolean {
  const q = new URLSearchParams(location.search);
  return q.has('state') && (q.has('code') || q.has('error'));
}

// finishSignIn redeems the code from the address bar and removes it.
export async function finishSignIn(): Promise<Session> {
  const q = new URLSearchParams(location.search);
  const raw = sessionStorage.getItem(KEY);
  sessionStorage.removeItem(KEY);
  const pending: Pending | null = raw ? JSON.parse(raw) : null;
  // The code must not stay in the address bar or the history.
  history.replaceState(null, '', pending?.returnTo ?? '/');
  if (!pending || q.get('state') !== pending.state) throw new Error('That sign-in was not started in this tab. Sign in again.');
  if (q.has('error')) throw new Error(`The identity provider did not sign you in (${q.get('error_description') ?? q.get('error')}).`);
  return api.redeem(q.get('code') ?? '', pending.verifier, redirectUri(), pending.nonce);
}
