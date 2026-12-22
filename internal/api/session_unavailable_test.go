package api_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/Busnes-app/ky_server_base/internal/api"
	"github.com/Busnes-app/ky_server_base/internal/store"
)

// lookupFailingStore answers every session or user lookup with err once armed.
type lookupFailingStore struct {
	store.Store
	armed atomic.Bool
	user  bool // fail the user read instead of the session read
	del   bool // fail only session deletes
	err   error
}

func (s *lookupFailingStore) Sessions() store.SessionStore {
	return lookupFailingSessions{SessionStore: s.Store.Sessions(), owner: s}
}

func (s *lookupFailingStore) Users() store.UserStore {
	return lookupFailingUsers{UserStore: s.Store.Users(), owner: s}
}

type lookupFailingSessions struct {
	store.SessionStore
	owner *lookupFailingStore
}

func (s lookupFailingSessions) GetSession(ctx context.Context, tokenHash string) (*store.Session, error) {
	if s.owner.armed.Load() && !s.owner.user && !s.owner.del {
		return nil, s.owner.err
	}
	return s.SessionStore.GetSession(ctx, tokenHash)
}

func (s lookupFailingSessions) DeleteSession(ctx context.Context, tokenHash string) error {
	if s.owner.armed.Load() && s.owner.del {
		return s.owner.err
	}
	return s.SessionStore.DeleteSession(ctx, tokenHash)
}

func (s lookupFailingSessions) DeleteSessions(ctx context.Context, tokenHashes ...string) error {
	if s.owner.armed.Load() && s.owner.del {
		return s.owner.err
	}
	return s.SessionStore.DeleteSessions(ctx, tokenHashes...)
}

type lookupFailingUsers struct {
	store.UserStore
	owner *lookupFailingStore
}

func (s lookupFailingUsers) GetUserByID(ctx context.Context, id string) (*store.User, error) {
	if s.owner.armed.Load() && s.owner.user && !s.owner.del {
		return nil, s.owner.err
	}
	return s.UserStore.GetUserByID(ctx, id)
}

// A session lookup the store cannot answer is never read as signed out: every authenticated
// route answers 503 without running its handler, and /api/auth/me does not say
// authenticated:false. A missing or expired session still reads as signed out.
func TestFailedSessionLookupIsUnavailableNotSignedOut(t *testing.T) {
	t.Parallel()
	outage := errors.New("database dial failed: private connection details")
	routes := []struct{ method, path string }{
		{"GET", "/api/auth/me"},
		{"GET", "/api/settings"},
		{"GET", "/api/admin/users"},
		{"GET", "/api/backup/status"},
		{"PUT", "/api/backup/schedule"},
		{"POST", "/api/auth/change-password"},
	}
	for _, tc := range []struct {
		name string
		user bool
		err  error
		want int // for the authenticated routes; /me and settings are 200 when signed out
	}{
		{"session read fails", false, outage, http.StatusServiceUnavailable},
		{"user read fails", true, outage, http.StatusServiceUnavailable},
		{"session missing", false, store.ErrNotFound, http.StatusUnauthorized},
		{"session expired", false, store.ErrSessionExpired, http.StatusUnauthorized},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv, st, cfg := setupTestServer(t)
			session := loginAs(t, srv, st, "lookup-admin", "admin")
			wrapped := &lookupFailingStore{Store: st, user: tc.user, err: tc.err}
			srv = api.NewServer(cfg, wrapped)
			wrapped.armed.Store(true)
			for _, r := range routes {
				w := adminDo(t, srv, session, r.method, r.path, map[string]any{"interval_sec": 3600, "current_password": "x", "new_password": "y"})
				body := w.Body.String()
				want := tc.want
				if want == http.StatusUnauthorized && (r.path == "/api/auth/me" || r.path == "/api/settings") {
					want = http.StatusOK
				}
				if w.Code != want {
					t.Errorf("%s %s: %d %s, want %d", r.method, r.path, w.Code, body, want)
					continue
				}
				if want == http.StatusServiceUnavailable {
					var got map[string]string
					if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil || got["code"] != "unavailable" || w.Header().Get("Retry-After") == "" {
						t.Errorf("%s %s: unavailable reply %q (Retry-After %q)", r.method, r.path, body, w.Header().Get("Retry-After"))
					}
					if strings.Contains(body, "private connection details") {
						t.Errorf("%s %s: reply exposes the store error: %s", r.method, r.path, body)
					}
				}
				if r.path == "/api/auth/me" && want == http.StatusOK && !strings.Contains(body, `"authenticated":false`) {
					t.Errorf("signed-out /me: %s", body)
				}
			}
			wrapped.armed.Store(false)
			if w := do(t, srv, "GET", "/api/backup/status", session); tc.err == outage && w.Code != http.StatusOK {
				t.Errorf("session lost after the outage: %d %s", w.Code, w.Body.String())
			}
		})
	}
}

// Sign-out whose session delete fails is not a sign-out: the token would keep working wherever it
// was copied. It answers 503 and leaves the cookies, and a retry after the outage ends the session.
func TestFailedSignOutKeepsTheSessionAndItsCookies(t *testing.T) {
	t.Parallel()
	srv, st, cfg := setupTestServer(t)
	session := loginAs(t, srv, st, "logout-admin", "admin")
	wrapped := &lookupFailingStore{Store: st, del: true, err: errors.New("database dial failed: private connection details")}
	srv = api.NewServer(cfg, wrapped)
	wrapped.armed.Store(true)
	w := adminDo(t, srv, session, "POST", "/api/auth/logout", nil)
	if w.Code != http.StatusServiceUnavailable {
		t.Fatalf("logout with a failing delete: %d %s, want 503", w.Code, w.Body.String())
	}
	if cookies := w.Result().Cookies(); len(cookies) != 0 {
		t.Fatalf("a failed sign-out touched the cookies: %v", cookies)
	}
	wrapped.armed.Store(false)
	if w := do(t, srv, "GET", "/api/auth/me", session); !strings.Contains(w.Body.String(), `"authenticated":true`) {
		t.Fatalf("the session should still be live after a failed sign-out: %s", w.Body.String())
	}
	if w := adminDo(t, srv, session, "POST", "/api/auth/logout", nil); w.Code != http.StatusOK || len(w.Result().Cookies()) == 0 {
		t.Fatalf("retried sign-out: %d %v", w.Code, w.Result().Cookies())
	}
	if w := do(t, srv, "GET", "/api/auth/me", session); !strings.Contains(w.Body.String(), `"authenticated":false`) {
		t.Fatalf("the session outlived a successful sign-out: %s", w.Body.String())
	}
}

// A disabled or deleted account is a definite answer, not an outage: the usual signed-out reply.
func TestDisabledOrDeletedUserIsSignedOut(t *testing.T) {
	t.Parallel()
	for _, gone := range []string{"disabled", "deleted"} {
		t.Run(gone, func(t *testing.T) {
			srv, st, _ := setupTestServer(t)
			session := loginAs(t, srv, st, "gone-"+gone, "admin")
			ctx := context.Background()
			if gone == "deleted" {
				if err := st.Users().DeleteUser(ctx, "usr_gone-"+gone); err != nil {
					t.Fatal(err)
				}
			} else {
				u, err := st.Users().GetUserByID(ctx, "usr_gone-"+gone)
				if err != nil {
					t.Fatal(err)
				}
				u.Status = "disabled"
				if err := st.Users().UpdateUser(ctx, u); err != nil {
					t.Fatal(err)
				}
			}
			if w := do(t, srv, "GET", "/api/backup/status", session); w.Code != http.StatusUnauthorized {
				t.Errorf("admin route: %d %s, want 401", w.Code, w.Body.String())
			}
			if w := do(t, srv, "GET", "/api/auth/me", session); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"authenticated":false`) {
				t.Errorf("/me: %d %s", w.Code, w.Body.String())
			}
		})
	}
}
