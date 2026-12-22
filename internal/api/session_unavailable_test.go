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
	if s.owner.armed.Load() && !s.owner.user {
		return nil, s.owner.err
	}
	return s.SessionStore.GetSession(ctx, tokenHash)
}

type lookupFailingUsers struct {
	store.UserStore
	owner *lookupFailingStore
}

func (s lookupFailingUsers) GetUserByID(ctx context.Context, id string) (*store.User, error) {
	if s.owner.armed.Load() && s.owner.user {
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
