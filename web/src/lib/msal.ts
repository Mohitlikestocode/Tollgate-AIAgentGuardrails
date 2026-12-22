/**
 * Sign in with Microsoft Entra ID, using OAuth 2.0 authorization code with PKCE. No library: PKCE is three primitives
 * (code verifier, code challenge, state) plus one hidden redirect, done in under a hundred lines. The token comes back
 * as the URL fragment and is stored under `tollgate.token`, so every live.ts call carries it as a bearer.
 *
 * To turn it on, build the site with:
 *   VITE_OIDC_AUTHORITY=https://login.microsoftonline.com/<tenant-id>/v2.0
 *   VITE_OIDC_CLIENT_ID=<application-id>
 *   VITE_OIDC_AUDIENCE=<application-id>    // this API's own audience
 * The redirect URI is this page's origin + "/login". Register it on the app's Authentication page.
 */

export interface OidcConfig {
  authority: string;
  clientId: string;
  audience: string;
  redirectUri: string;
}

export function oidcConfig(): OidcConfig | null {
  const authority = import.meta.env.VITE_OIDC_AUTHORITY;
  const clientId = import.meta.env.VITE_OIDC_CLIENT_ID;
  const audience = import.meta.env.VITE_OIDC_AUDIENCE ?? clientId;
  if (!authority || !clientId) return null;
  return { authority, clientId, audience, redirectUri: `${location.origin}/login` };
}

/** Random base64url. 32 bytes is what Microsoft asks for the PKCE verifier. */
function rand(bytes = 32): string {
  const a = new Uint8Array(bytes);
  crypto.getRandomValues(a);
  return b64url(a);
}

function b64url(buf: ArrayBuffer | Uint8Array): string {
  const bytes = buf instanceof Uint8Array ? buf : new Uint8Array(buf);
  let s = '';
  for (const b of bytes) s += String.fromCharCode(b);
  return btoa(s).replace(/\+/g, '-').replace(/\//g, '_').replace(/=+$/, '');
}

async function sha256(text: string): Promise<string> {
  return b64url(await crypto.subtle.digest('SHA-256', new TextEncoder().encode(text)));
}

const STATE = 'tg.oidc.state';
const VERIFIER = 'tg.oidc.verifier';
const RETURN_TO = 'tg.oidc.return';

/** Sends the browser to Microsoft's sign-in page. The user comes back to /login with a code in the URL. */
export async function startSignIn(cfg: OidcConfig, returnTo = '/app/home'): Promise<void> {
  const verifier = rand();
  const state = rand(16);
  sessionStorage.setItem(VERIFIER, verifier);
  sessionStorage.setItem(STATE, state);
  sessionStorage.setItem(RETURN_TO, returnTo);
  const url = new URL(`${cfg.authority.replace(/\/$/, '')}/oauth2/v2.0/authorize`);
  url.searchParams.set('client_id', cfg.clientId);
  url.searchParams.set('response_type', 'code');
  url.searchParams.set('redirect_uri', cfg.redirectUri);
  url.searchParams.set('response_mode', 'fragment');
  url.searchParams.set('scope', `${cfg.audience}/.default openid profile offline_access`);
  url.searchParams.set('state', state);
  url.searchParams.set('code_challenge', await sha256(verifier));
  url.searchParams.set('code_challenge_method', 'S256');
  location.assign(url.toString());
}

interface SignInResult { token: string; returnTo: string }

/** Reads the code and state from the URL fragment and trades them for an access token. */
export async function completeSignIn(cfg: OidcConfig): Promise<SignInResult | null> {
  const hash = location.hash.startsWith('#') ? location.hash.slice(1) : '';
  if (!hash) return null;
  const params = new URLSearchParams(hash);
  const code = params.get('code');
  const state = params.get('state');
  if (!code || !state) return null;
  const expected = sessionStorage.getItem(STATE);
  const verifier = sessionStorage.getItem(VERIFIER);
  if (!expected || state !== expected || !verifier) throw new Error('This sign-in was not started here. Try again.');
  const body = new URLSearchParams({
    client_id: cfg.clientId,
    grant_type: 'authorization_code',
    code,
    redirect_uri: cfg.redirectUri,
    code_verifier: verifier,
    scope: `${cfg.audience}/.default openid profile offline_access`,
  });
  const res = await fetch(`${cfg.authority.replace(/\/$/, '')}/oauth2/v2.0/token`, {
    method: 'POST', headers: { 'Content-Type': 'application/x-www-form-urlencoded' }, body,
  });
  if (!res.ok) {
    const detail = await res.text().catch(() => '');
    throw new Error(`Microsoft refused the sign-in (${res.status}). ${detail.slice(0, 200)}`);
  }
  const data = await res.json();
  sessionStorage.removeItem(STATE);
  sessionStorage.removeItem(VERIFIER);
  const returnTo = sessionStorage.getItem(RETURN_TO) ?? '/app/home';
  sessionStorage.removeItem(RETURN_TO);
  history.replaceState(null, '', location.pathname);
  return { token: data.access_token as string, returnTo };
}
