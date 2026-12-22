package api

import (
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/Busnes-app/ky-primitives/password"
	"github.com/Busnes-app/ky_server_base/internal/auth"
	"github.com/Busnes-app/ky_server_base/internal/crypto"
	"github.com/Busnes-app/ky_server_base/internal/store"
)

type LoginRequest struct {
	Username     string `json:"username"`
	Password     string `json:"password"`
	CaptchaToken string `json:"captcha_token,omitempty"`
}

func (s *Server) handlePoWChallenge(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		s.writeError(w, http.StatusMethodNotAllowed, "Method not allowed")
		return
	}

	challenge, err := auth.GeneratePoWChallenge(s.config.Captcha.DifficultyPoW, s.config.Security.SessionSecret)
	if err != nil {
		s.writeError(w, http.StatusInternalServerError, "Failed to generate PoW challenge")
		return
	}

	s.writeJSON(w, http.StatusOK, challenge)
}

// Per account and client: a password guess against one account from one client (IPv6 by
// /64). Keyed on both, so nobody elsewhere can lock the admin out by guessing at it.
const (
	loginAccountLimit  = 10
	loginAccountWindow = 15 * time.Minute
)

// loginDummy is the hash unknown and password-less names verify against. It is minted on
// first use and kept only once minted, so a mint shed under load is retried next time.
var loginDummy struct {
	mu   sync.Mutex
	hash string
}

func loginDummyHash() (string, error) {
	loginDummy.mu.Lock()
	defer loginDummy.mu.Unlock()
	if loginDummy.hash != "" {
		return loginDummy.hash, nil
	}
	h, err := password.Hash(crypto.RandomHex(32))
	if err != nil {
		return "", err
	}
	loginDummy.hash = h
	return h, nil
}

// writeAuthBusy answers a password check the derivation budget shed (password.ErrBusy):
// the server saying "not now", not the user getting the password wrong.
func (s *Server) writeAuthBusy(w http.ResponseWriter) {
	w.Header().Set("Retry-After", "1")
	s.writeError(w, http.StatusServiceUnavailable, "Authentication temporarily unavailable")
}

func (s *Server) handleLogin(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		s.writeError(w, http.StatusMethodNotAllowed, "Method not allowed")
		return
	}
	client := s.limiterIP(r)
	if !s.allowPerIP(r, "login", 20, time.Minute) {
		s.writeError(w, http.StatusTooManyRequests, "Too many login attempts")
		return
	}

	var req LoginRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		s.writeError(w, http.StatusBadRequest, "Invalid request body")
		return
	}

	req.Username = strings.TrimSpace(req.Username)
	if req.Username == "" || req.Password == "" {
		s.writeError(w, http.StatusBadRequest, "Username and password are required")
		return
	}

	// Verify PoW CAPTCHA if enabled. A solved puzzle buys one attempt.
	if s.config.Captcha.Provider == "pow" {
		valid := false
		if s.store.Driver() == "postgres" {
			salt, expires, ok := auth.CheckPoWSolution(req.CaptchaToken, s.config.Security.SessionSecret)
			if ok {
				var err error
				valid, err = s.store.Coordination().SpendChallenge(r.Context(), salt, expires*1000+999)
				if err != nil {
					s.writeError(w, http.StatusServiceUnavailable, "Authentication temporarily unavailable")
					return
				}
			}
		} else {
			valid = auth.VerifyPoWSolution(req.CaptchaToken, s.config.Security.SessionSecret, s.powSpent)
		}
		if !valid {
			s.writeError(w, http.StatusForbidden, "Security check failed. Please complete the CAPTCHA puzzle.")
			return
		}
	}

	// Reserved before any password hashing, so concurrent guesses cannot all slip past a
	// window none of them has filled yet. An exhausted window answers exactly like a wrong
	// password, for known and unknown names alike. The name is hashed so a key stays small.
	accountKey := "login-account:" + crypto.SHA256Hex([]byte(strings.ToLower(req.Username)))[:32] + "|" + client
	refund, allowed, err := s.reserveAttempt(r.Context(), accountKey, loginAccountLimit, loginAccountWindow)
	if err != nil {
		s.writeError(w, http.StatusServiceUnavailable, "Authentication temporarily unavailable")
		return
	}
	if !allowed {
		s.writeError(w, http.StatusUnauthorized, "Invalid credentials")
		return
	}

	user, err := s.store.Users().GetUserByUsername(r.Context(), req.Username)
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		refund()
		s.writeError(w, http.StatusInternalServerError, "Authentication error")
		return
	}
	// An unknown or password-less name verifies against loginDummyHash, so it costs what a
	// wrong password costs and meets the same derivation budget: under load both answer 503,
	// never 401 for one and 503 for the other.
	known := user != nil && user.PasswordHash != ""
	stored := ""
	if known {
		stored = user.PasswordHash
	} else if stored, err = loginDummyHash(); err != nil {
		refund()
		if errors.Is(err, password.ErrBusy) {
			s.writeAuthBusy(w)
			return
		}
		s.writeError(w, http.StatusInternalServerError, "Authentication error")
		return
	}
	ok, err := s.verifyPassword(req.Password, stored)
	if errors.Is(err, password.ErrBusy) {
		// The server shed the derivation; the guess was never checked, so it is not a strike.
		refund()
		s.writeAuthBusy(w)
		return
	}
	// A disabled account answers like a wrong password, so the status cannot enumerate it.
	if !known || err != nil || !ok || user.Status != "active" {
		s.writeError(w, http.StatusUnauthorized, "Invalid credentials")
		return
	}
	refund() // only failures stay counted

	// Issue active session
	_, _, err = s.sessions.IssueSession(r.Context(), w, r, user)
	if err != nil {
		s.writeError(w, http.StatusInternalServerError, "Failed to issue session")
		return
	}

	_ = s.store.Audit().LogAudit(r.Context(), &store.AuditRecord{
		UserID:   user.ID,
		Action:   "auth.login",
		Resource: "session",
	})

	s.writeJSON(w, http.StatusOK, map[string]any{
		"authenticated": true,
		"user":          user,
	})
}

func (s *Server) handleLogout(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		s.writeError(w, http.StatusMethodNotAllowed, "Method not allowed")
		return
	}
	if err := s.sessions.RevokeSession(r.Context(), w, r); err != nil {
		s.writeUnavailable(w, err) // still signed in: the cookies stay so a retry can end the session
		return
	}
	s.writeJSON(w, http.StatusOK, map[string]bool{"logged_out": true})
}

func (s *Server) handleMe(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store") // the answer is per session and may set a cookie
	// AuthenticateRequest lets a must-change-password session through on this route (and on
	// change-password and logout), so ErrPasswordChangeRequired never arrives here
	// (TestPasswordChangeRequiredSessionReachesMeSignOutAndChange).
	user, sess, err := s.sessions.AuthenticateRequest(r)
	if err != nil && !auth.SignedOut(err) {
		s.writeUnavailable(w, err)
		return
	}
	if err != nil {
		s.writeJSON(w, http.StatusOK, map[string]bool{"authenticated": false})
		return
	}
	// A browser that lost its CSRF cookie gets it back here, or it could never sign out.
	s.sessions.RestoreCSRFCookie(w, r, sess)

	s.writeJSON(w, http.StatusOK, map[string]any{
		"authenticated": true,
		"user":          user,
	})
}
