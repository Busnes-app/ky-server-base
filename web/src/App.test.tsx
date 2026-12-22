import { afterEach, expect, it, vi } from 'vitest';
import { cleanup, fireEvent, render, screen } from '@testing-library/react';
import { App } from './App';

afterEach(() => { cleanup(); vi.unstubAllGlobals(); localStorage.clear(); });

const json = (body: unknown, status = 200) =>
  new Response(JSON.stringify(body), { status, headers: { 'Content-Type': 'application/json' } });

async function sha256Hex(text: string): Promise<string> {
  const buf = await crypto.subtle.digest('SHA-256', new TextEncoder().encode(text));
  return Array.from(new Uint8Array(buf)).map((b) => b.toString(16).padStart(2, '0')).join('');
}

const ada = { username: 'ada', role: 'admin', sso_provider: 'local' };

function stub(me: () => Response | Promise<Response>, routes: Record<string, () => Response | Promise<Response>> = {}) {
  const fetchMock = vi.fn(async (input: RequestInfo | URL) => {
    const url = String(input);
    if (url === '/api/auth/me') return me();
    if (url === '/api/settings') return json({ app_name: 'Test' });
    if (routes[url]) return routes[url]();
    return new Promise<Response>(() => {}); // page data is not under test
  });
  vi.stubGlobal('fetch', fetchMock);
  return fetchMock;
}

for (const [name, me] of [
  ['a 503 from the server', () => json({ error: 'Test is temporarily unavailable; try again', code: 'unavailable' }, 503)],
  ['a 504 from the proxy', () => new Response('', { status: 504 })],
  ['no answer', () => Promise.reject(new TypeError('Failed to fetch'))],
] as const) {
  it(`keeps the user signed in on ${name} and retries`, async () => {
    localStorage.setItem('ky_theme', 'nord');
    let down = true;
    stub(() => (down ? me() : json({ authenticated: true, user: { username: 'ada', role: 'admin', sso_provider: 'local' } })));
    render(<App />);
    expect((await screen.findByRole('alert')).textContent).toContain('You have not been signed out');
    expect(screen.queryByRole('button', { name: /sign in/i })).toBeNull();
    expect(localStorage.getItem('ky_theme')).toBe('nord');
    down = false;
    fireEvent.click(screen.getByRole('button', { name: 'Try again' }));
    expect(await screen.findByRole('button', { name: 'Sign out' })).toBeTruthy();
    expect(screen.queryByRole('alert')).toBeNull();
  });
}

it('shows the sign-in form only for a definite authenticated:false', async () => {
  stub(() => json({ authenticated: false }));
  render(<App />);
  expect(await screen.findByRole('button', { name: /sign in/i })).toBeTruthy();
  expect(screen.queryByText(/temporarily unavailable/)).toBeNull();
});

it('shows the unavailable view, not the app, when /me fails right after sign-in', async () => {
  const challenge = { algorithm: 'SHA-256', salt: 's', challenge: await sha256Hex('s1'), maxnumber: 1, expires_at: 0, signature: 'x' };
  let signedIn = false;
  stub(() => (signedIn ? json({ error: 'Test is temporarily unavailable; try again', code: 'unavailable' }, 503) : json({ authenticated: false })), {
    '/api/auth/pow-challenge': () => json(challenge),
    '/api/auth/login': () => { signedIn = true; return json({ authenticated: true, user: ada }); },
  });
  const { container } = render(<App />);
  await screen.findByText('Security check verified.');
  fireEvent.change(container.querySelector('input[type="text"]')!, { target: { value: 'ada' } });
  fireEvent.change(container.querySelector('input[type="password"]')!, { target: { value: 'a long password!' } });
  fireEvent.click(screen.getByRole('button', { name: /sign in/i }));
  expect((await screen.findByRole('alert')).textContent).toContain('temporarily unavailable');
  expect(screen.queryByRole('button', { name: 'Sign out' })).toBeNull();
});

it('stays signed in when sign-out does not reach the server, and signs out on a retry', async () => {
  let logout = json({ error: 'Test is temporarily unavailable; try again', code: 'unavailable' }, 503);
  stub(() => json({ authenticated: true, user: ada }), { '/api/auth/logout': () => logout });
  render(<App />);
  fireEvent.click(await screen.findByRole('button', { name: 'Sign out' }));
  expect((await screen.findByRole('alert')).textContent).toContain("You're not signed out yet");
  expect(screen.getByRole('button', { name: 'Sign out' })).toBeTruthy();
  logout = json({ logged_out: true });
  fireEvent.click(screen.getByRole('button', { name: 'Sign out' }));
  expect(await screen.findByRole('button', { name: /sign in/i })).toBeTruthy();
});

for (const [name, meAfter, signedOut, logouts] of [
  ['/me restores the CSRF cookie', () => json({ authenticated: true, user: ada }), true, 2],
  ['/me says signed out', () => json({ authenticated: false }), true, 1],
  ['/me is unavailable', () => json({ error: 'Test is temporarily unavailable; try again', code: 'unavailable' }, 503), false, 1],
] as const) {
  it(`answers a sign-out refused for a lost CSRF cookie when ${name}`, async () => {
    let refused = false;
    const fetchMock = stub(() => (refused ? meAfter() : json({ authenticated: true, user: ada })), {
      '/api/auth/logout': () => {
        if (refused) return json({ logged_out: true });
        refused = true;
        return json({ error: 'Invalid CSRF token' }, 403);
      },
    });
    render(<App />);
    fireEvent.click(await screen.findByRole('button', { name: 'Sign out' }));
    if (signedOut) {
      expect(await screen.findByRole('button', { name: /sign in/i })).toBeTruthy();
    } else {
      expect((await screen.findByRole('alert')).textContent).toContain("You're not signed out yet");
      expect(screen.getByRole('button', { name: 'Sign out' })).toBeTruthy();
    }
    const calls = fetchMock.mock.calls.map(([input]) => String(input));
    expect(calls.filter((u) => u === '/api/auth/logout')).toHaveLength(logouts);
    expect(calls.filter((u) => u === '/api/auth/me')).toHaveLength(2);
  });
}

// A 401 from sign-out may come from something in front of the app: it signs out only when
// /me then says authenticated:false.
for (const [name, logouts, mes, signedOut] of [
  ['401, then /me says signed out', [401], [false], true],
  ['401 while /me still says signed in', [401], [true], false],
  ['403, retry, 401, then /me says signed out', [403, 401], [true, false], true],
  ['403, retry, 401 while /me still says signed in', [403, 401], [true, true], false],
] as const) {
  it(`answers a sign-out that gets ${name}`, async () => {
    let logoutCalls = 0;
    let meCalls = 0;
    const fetchMock = stub(() => {
      meCalls += 1;
      if (meCalls === 1) return json({ authenticated: true, user: ada });
      const authenticated = mes[Math.min(meCalls - 2, mes.length - 1)];
      return json(authenticated ? { authenticated, user: ada } : { authenticated });
    }, {
      '/api/auth/logout': () => json({ error: 'refused' }, logouts[Math.min(logoutCalls++, logouts.length - 1)]),
    });
    render(<App />);
    fireEvent.click(await screen.findByRole('button', { name: 'Sign out' }));
    if (signedOut) {
      expect(await screen.findByRole('button', { name: /sign in/i })).toBeTruthy();
    } else {
      expect((await screen.findByRole('alert')).textContent).toContain("You're not signed out yet");
      expect(screen.getByRole('button', { name: 'Sign out' })).toBeTruthy();
    }
    const calls = fetchMock.mock.calls.map(([input]) => String(input));
    expect(calls.filter((u) => u === '/api/auth/logout')).toHaveLength(logouts.length);
    expect(calls.filter((u) => u === '/api/auth/me')).toHaveLength(1 + mes.length);
  });
}
