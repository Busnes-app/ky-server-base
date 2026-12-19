package api_test

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/Busnes-app/ky-primitives/password"
	"github.com/Busnes-app/ky_server_base/internal/api"
	"github.com/Busnes-app/ky_server_base/internal/store"
)

// password.ErrBusy is the server declining to derive, not a wrong password: the library asks
// for 503 and no lockout strike. A 401 here told a user with the right password it was wrong
// and spent their account window; the unknown-name path must shed the same way, or the status
// tells known names from unknown ones under load.
func TestShedPasswordCheckAnswers503AndIsNotAStrike(t *testing.T) {
	t.Parallel()
	srv, st, _ := setupTestServer(t)
	const pass = "SuperSecretPass123!"
	if err := st.Users().CreateUser(context.Background(), &store.User{
		ID: "usr_frank", Username: "frank", PasswordHash: cachedTestPasswordHash(t), Role: "user", Status: "active", SSOProvider: "local",
	}); err != nil {
		t.Fatal(err)
	}
	var shed atomic.Bool
	shed.Store(true)
	api.SetPasswordVerifierForTest(srv, func(plaintext, encoded string) (bool, error) {
		if shed.Load() {
			return false, password.ErrBusy
		}
		return password.Verify(plaintext, encoded)
	})
	const peer = "198.51.100.7:41000"
	request := func(name string) (*http.Request, []byte) {
		body, _ := json.Marshal(map[string]string{"username": name, "password": pass})
		req := httptest.NewRequest(http.MethodPost, "/api/auth/login", bytes.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.RemoteAddr = peer
		return req, body
	}
	once := func(name string) *httptest.ResponseRecorder {
		req, _ := request(name)
		w := httptest.NewRecorder()
		srv.ServeHTTP(w, req)
		return w
	}
	// The real budget is shared with every parallel test, so these honour Retry-After.
	settled := func(name string) *httptest.ResponseRecorder {
		req, body := request(name)
		return serveLogin(srv, req, body)
	}

	// More shed checks than the account window (10) admits, all under the per-client 20/min.
	for i := 1; i <= 12; i++ {
		if w := once("frank"); w.Code != http.StatusServiceUnavailable || w.Header().Get("Retry-After") == "" {
			t.Fatalf("known name, shed check %d: %d %q %s", i, w.Code, w.Header().Get("Retry-After"), w.Body.String())
		}
	}
	for i := 1; i <= 3; i++ {
		if w := once("nobody"); w.Code != http.StatusServiceUnavailable {
			t.Fatalf("unknown name, shed check %d: %d %s; must match the known name's 503", i, w.Code, w.Body.String())
		}
	}

	shed.Store(false)
	if w := settled("frank"); w.Code != http.StatusOK {
		t.Fatalf("sign-in after shed checks: %d %s; shed checks were counted as failures", w.Code, w.Body.String())
	}
	if w := settled("nobody"); w.Code != http.StatusUnauthorized {
		t.Fatalf("unknown name once the budget is free: %d %s", w.Code, w.Body.String())
	}
}
