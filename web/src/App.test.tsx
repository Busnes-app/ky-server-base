import { afterEach, expect, it, vi } from 'vitest';
import { cleanup, fireEvent, render, screen } from '@testing-library/react';
import { App } from './App';

afterEach(() => { cleanup(); vi.unstubAllGlobals(); localStorage.clear(); });

const json = (body: unknown, status = 200) =>
  new Response(JSON.stringify(body), { status, headers: { 'Content-Type': 'application/json' } });

function stub(me: () => Response | Promise<Response>) {
  const fetchMock = vi.fn(async (input: RequestInfo | URL) => {
    const url = String(input);
    if (url === '/api/auth/me') return me();
    if (url === '/api/settings') return json({ app_name: 'Test' });
    return new Promise<Response>(() => {}); // page data and the sign-in CAPTCHA are not under test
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
