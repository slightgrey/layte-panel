package api

import (
	"net/http"

	"github.com/slightgrey/layte-panel/internal/auth"
)

// "Login as": an admin views the panel as a site login, with exactly that
// login's rights, and switches back. It is a mark on the admin's own session
// (see loadSession), so the login's password, 2FA and sessions aren't
// involved, and logging out ends both.

// POST /api/v1/users/{id}/login-as
func (s *server) handleLoginAs(w http.ResponseWriter, r *http.Request) {
	u, ok := s.siteAccount(w, r) // never another admin
	if !ok {
		return
	}
	si, _ := sessionFrom(r.Context())
	csrf, ok := s.setViewAs(w, r, si, u.ID)
	if !ok {
		return
	}
	s.auditPanel(r, "user.login_as", map[string]any{"id": u.ID, "username": u.Username})
	s.Log.Info("login as", "admin", si.User.Username, "user", u.Username, "ip", clientIP(r, s.Config.TrustedProxies))
	admin := si.User
	writeJSON(w, http.StatusOK, meJSON(sessionInfo{User: u, Admin: &admin}, csrf))
}

// POST /api/v1/auth/switch-back
func (s *server) handleSwitchBack(w http.ResponseWriter, r *http.Request) {
	si, _ := sessionFrom(r.Context())
	if si.Admin == nil {
		writeError(w, http.StatusConflict, "not_viewing_as", "you aren't viewing the panel as another user")
		return
	}
	csrf, ok := s.setViewAs(w, r, si, 0)
	if !ok {
		return
	}
	s.auditPanel(r, "user.switch_back", nil)
	writeJSON(w, http.StatusOK, meJSON(sessionInfo{User: *si.Admin}, csrf))
}

// setViewAs marks the session (0 = switch back) and returns its new CSRF token.
func (s *server) setViewAs(w http.ResponseWriter, r *http.Request, si sessionInfo, userID int64) (string, bool) {
	csrf, _, err := auth.NewToken()
	if err != nil {
		s.internalError(w, "new csrf token", err)
		return "", false
	}
	if err := s.Store.SetViewAs(r.Context(), si.Session.TokenHash, userID, csrf); err != nil {
		s.internalError(w, "login as", err)
		return "", false
	}
	return csrf, true
}
