package api

import (
	"net/http"

	"github.com/slightgrey/layte-panel/internal/actions"
	"github.com/slightgrey/layte-panel/internal/sites"
	"github.com/slightgrey/layte-panel/internal/store"
)

// GET /api/v1/ssl — every certificate on the server with its expiry state,
// linked to the site that uses it.
func (s *server) handleListSSL(w http.ResponseWriter, r *http.Request) {
	var certs []actions.Certificate
	if err := s.Agent.Call(r.Context(), "ssl.list", actorOf(r), nil, &certs); err != nil {
		e := s.agentError("ssl.list", err)
		writeError(w, http.StatusBadGateway, e.Code, e.Message)
		return
	}
	siteList, err := s.Store.ListSites(r.Context())
	if err != nil {
		s.internalError(w, "list sites", err)
		return
	}
	sc, err := s.scopeOf(r)
	if err != nil {
		s.internalError(w, "list certificates", err)
		return
	}
	out := []sites.CertStatus{}
	for _, cs := range sites.CertStatuses(certs, siteList, s.Now()) {
		if sc != nil && (cs.SiteID == 0 || !sc.has(cs.SiteID)) { // site accounts: their own certificates only
			continue
		}
		out = append(out, cs)
	}
	email := ""
	if !isSiteUser(r) { // the admin's Let's Encrypt address
		email, _ = s.Store.Setting(r.Context(), store.SettingLetsEncryptEmail)
	}
	writeJSON(w, http.StatusOK, map[string]any{"certificates": out, "email": email})
}

// POST /api/v1/sites/{id}/ssl {email, delete_old_cert} — issue a certificate and enable HTTPS.
func (s *server) handleIssueSSL(w http.ResponseWriter, r *http.Request) {
	site, ok := s.loadSite(w, r)
	if !ok {
		return
	}
	var req struct {
		Email         string `json:"email"`
		DeleteOldCert bool   `json:"delete_old_cert"` // adopted sites switching from their own certificate
	}
	if !decodeJSON(w, r, &req) {
		return
	}
	jobID, err := s.sites.IssueSSL(r.Context(), actorOf(r), site, req.Email, req.DeleteOldCert, !isSiteUser(r))
	if err != nil {
		s.writeSiteError(w, "issue ssl", err)
		return
	}
	writeJSON(w, http.StatusAccepted, map[string]any{"job_id": jobID, "site_id": site.ID})
}

// POST /api/v1/sites/{id}/ssl/renew {dry_run} — renew now, or test renewal (job).
func (s *server) handleRenewSSL(w http.ResponseWriter, r *http.Request) {
	site, ok := s.loadSite(w, r)
	if !ok {
		return
	}
	var req struct {
		DryRun bool `json:"dry_run"`
	}
	if !decodeJSON(w, r, &req) {
		return
	}
	jobID, err := s.sites.RenewSSL(r.Context(), actorOf(r), site, req.DryRun)
	if err != nil {
		s.writeSiteError(w, "renew ssl", err)
		return
	}
	writeJSON(w, http.StatusAccepted, map[string]any{"job_id": jobID, "site_id": site.ID})
}

// DELETE /api/v1/sites/{id}/ssl — back to HTTP and revoke the certificate.
func (s *server) handleRemoveSSL(w http.ResponseWriter, r *http.Request) {
	site, ok := s.loadSite(w, r)
	if !ok {
		return
	}
	jobID, err := s.sites.RemoveSSL(r.Context(), actorOf(r), site)
	if err != nil {
		s.writeSiteError(w, "remove ssl", err)
		return
	}
	writeJSON(w, http.StatusAccepted, map[string]any{"job_id": jobID, "site_id": site.ID})
}
