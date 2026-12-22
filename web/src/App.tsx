import React, { useEffect, useState } from 'react';
import { AppHeader } from './components/AppHeader';
import { Dashboard } from './pages/Dashboard';
import { Login } from './pages/Login';
import { ChangePassword } from './pages/ChangePassword';
import { Backup } from './pages/Backup';
import { SCIMAdmin } from './pages/SCIMAdmin';
import { Settings } from './pages/Settings';
import { Appearance } from './pages/Appearance';
import './styles/theme.css';
import './ky-ui/tokens.css';
import './ky-ui/navigation.css';
import './ky-ui/appearance.css';
import './ky-ui/appearance-themes.css';
import { secureFetch } from './api';

export const App: React.FC = () => {
  const [user, setUser] = useState<any>(null);
  const [notice, setNotice] = useState('');
  const [loading, setLoading] = useState<boolean>(true);
  const [activeTab, setActiveTab] = useState<string>('dashboard');
  const [settings, setSettings] = useState<any>(null);
  const [changingPassword, setChangingPassword] = useState(false);
  // Remounting Login solves a fresh CAPTCHA: the last token was spent on the sign-in.
  const [loginKey, setLoginKey] = useState(0);

  // A failed session lookup (503, or no answer) is not a sign-out: the sign-in form is only
  // for a real "authenticated: false", and nothing stored in the browser is cleared.
  const [unavailable, setUnavailable] = useState(false);
  // The busy retry button is aria-disabled, not disabled, so keyboard focus stays on it.
  const [retrying, setRetrying] = useState(false);
  const checkAuth = async (retry = false) => {
    if (retry) setRetrying(true);
    let down = false;
    try {
      const [authResp, setResp] = await Promise.all([fetch('/api/auth/me'), fetch('/api/settings').catch(() => null)]);
      if (setResp?.ok) setSettings(await setResp.json());
      // The server answers 503 when it cannot reach its database; a proxy may answer 502/504
      // or 429. Anything else (a 401 or 404 from a proxy) is not an outage: sign in.
      if (authResp.status >= 500 || authResp.status === 429) {
        down = true;
        return;
      }
      const a = authResp.ok ? await authResp.json() : { authenticated: false };
      if (a.authenticated) setUser(a.user);
    } catch (err) {
      console.error('Initialization error:', err);
      down = true;
    } finally {
      setUnavailable(down);
      setRetrying(false);
      setLoading(false);
    }
  };

  useEffect(() => {
    void checkAuth();
  }, []);

  // /api/settings returns more fields once authenticated, so re-read it after login.
  const loadSettings = async () => {
    const resp = await fetch('/api/settings');
    if (resp.ok) {
      const s = await resp.json();
      setSettings(s);
    }
  };

  // Only a server answer ends the session: on a 503 or no answer the cookie is still set, so
  // say so instead of showing the sign-in page. A 403 means this browser lost its CSRF cookie:
  // /api/auth/me issues it again, so ask once and retry. A 401 may come from something in front
  // of the app, so it signs out only when /me says authenticated:false.
  const handleLogout = async () => {
    const logout = () => secureFetch('/api/auth/logout', { method: 'POST' }).catch(() => null);
    const me = () => fetch('/api/auth/me').then((r) => (r.ok ? r.json() : null)).catch(() => null);
    let response = await logout();
    let signedOut = response?.ok === true;
    if (response?.status === 403) {
      const state = await me();
      if (state?.authenticated === true) response = await logout();
      signedOut = state?.authenticated === false || response?.ok === true;
    }
    if (response?.status === 401) signedOut = (await me())?.authenticated === false;
    if (!signedOut) {
      setNotice("You're not signed out yet. Try again.");
      return;
    }
    setNotice('');
    setUser(null);
  };

  if (loading) {
    return (
      <div style={{ minHeight: '100vh', display: 'flex', alignItems: 'center', justifyContent: 'center', background: 'var(--bg)', color: 'var(--ink)' }}>
        Loading {settings?.app_name || 'Busnes.app'}...
      </div>
    );
  }

  if (unavailable) {
    const name = settings?.app_name || 'Busnes.app';
    return (
      <main style={{ minHeight: '100vh', display: 'flex', alignItems: 'center', justifyContent: 'center', padding: 16 }}>
        <div className="panel" role="alert" style={{ maxWidth: 420 }}>
          <p>{name} is temporarily unavailable. You have not been signed out; try again in a moment.</p>
          <button type="button" style={{ marginTop: 16 }} aria-disabled={retrying}
            onClick={() => { if (!retrying) void checkAuth(true); }}>
            {retrying ? 'Trying…' : 'Try again'}
          </button>
        </div>
      </main>
    );
  }

  if (!user) {
    return (
      <>
      {notice && <p role="status" style={{ padding: 16 }}>{notice}</p>}
      <Login
        key={loginKey}
        appName={settings?.app_name || 'Busnes.app'}
        onSuccess={async (u) => {
          // A Secure session cookie is dropped on a plain-HTTP page, so a 200 from login does
          // not mean the browser is signed in: ask the server before showing the app.
          const resp = await fetch('/api/auth/me').catch(() => null);
          const me = resp?.ok ? await resp.json().catch(() => null) : null;
          if (me?.authenticated !== true && me?.authenticated !== false) { // no definite answer
            setUnavailable(true);
            return;
          }
          if (me.authenticated === false) {
            setNotice(window.location.protocol === 'http:'
              ? 'Signed in, but this browser did not keep the session: the server only sends its cookie over HTTPS. Open this server at its https:// address (KY_APP_URL).'
              : 'Signed in, but this browser did not keep the session cookie. Check that cookies are allowed for this site.');
            setLoginKey((k) => k + 1);
            return;
          }
          setNotice('');
          setUser(u);
          void loadSettings();
        }}
      />
      </>
    );
  }

  if (user.must_change_password || changingPassword) {
    return <ChangePassword onLogout={handleLogout}
      onCancel={user.must_change_password ? undefined : () => setChangingPassword(false)}
      onComplete={() => {
        setChangingPassword(false);
        setUser(null);
        setNotice('Password changed. Sign in with your new password.');
      }} />;
  }

  return (
    <div className="app-shell">
      <AppHeader
        appName={settings?.app_name || 'Busnes.app'}
        activeTab={activeTab}
        onTabChange={(tab) => setActiveTab(tab)}
        user={user}
        onLogout={handleLogout}
        onChangePassword={user.sso_provider === 'local' ? () => setChangingPassword(true) : undefined}
      />

      <main className="app-main">
        {notice && <p role="alert" style={{ padding: 16 }}>{notice}</p>}
        {activeTab === 'dashboard' && <Dashboard settings={settings} user={user} onNavigate={(tab) => setActiveTab(tab)} />}
        {activeTab === 'scim' && <SCIMAdmin />}
        {activeTab === 'backup' && <Backup />}
        {activeTab === 'settings' && <Settings settings={settings} isAdmin={user.role === 'admin'} />}
        {activeTab === 'appearance' && <Appearance />}
      </main>
    </div>
  );
};
