package api

import (
	"net/http"

	"github.com/slightgrey/layte-panel/internal/sites"
)

// GET /api/v1/node/versions — the Node.js versions a site can use.
func (s *server) handleNodeVersions(w http.ResponseWriter, r *http.Request) {
	info, err := s.sites.NodeInfo(r.Context(), actorOf(r))
	if err != nil {
		s.writeSiteError(w, "node versions", err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"versions": info.Versions})
}

// GET /api/v1/sites/{id}/app — how the site's Node.js app is doing. Variables
// are listed by name only.
func (s *server) handleAppStatus(w http.ResponseWriter, r *http.Request) {
	site, ok := s.loadSite(w, r)
	if !ok {
		return
	}
	st, err := s.sites.AppStatus(r.Context(), actorOf(r), site)
	if err != nil {
		s.writeSiteError(w, "app status", err)
		return
	}
	// Site logins see what a build may use, not the server's RAM.
	if sc, err := s.scopeOf(r); err != nil || sc != nil {
		st.TotalMemoryMB, st.FreeMemoryMB = 0, 0
	}
	writeJSON(w, http.StatusOK, st)
}

// PUT /api/v1/sites/{id}/app {spa} or {node, start, memory_mb} — 202 {job_id}.
func (s *server) handleSetApp(w http.ResponseWriter, r *http.Request) {
	site, ok := s.loadSite(w, r)
	if !ok {
		return
	}
	var req sites.AppFields
	if !decodeJSON(w, r, &req) {
		return
	}
	jobID, err := s.sites.SetApp(r.Context(), actorOf(r), site, req)
	s.jobStarted(w, "app settings", jobID, site.ID, err)
}

// PUT /api/v1/sites/{id}/app/variables {set: {name: value}, remove: [name]} — 202 {job_id}.
func (s *server) handleSetAppVars(w http.ResponseWriter, r *http.Request) {
	site, ok := s.loadSite(w, r)
	if !ok {
		return
	}
	var req struct {
		Set    map[string]string `json:"set"`
		Remove []string          `json:"remove"`
	}
	if !decodeJSON(w, r, &req) {
		return
	}
	jobID, err := s.sites.SetAppVars(r.Context(), actorOf(r), site, req.Set, req.Remove)
	s.jobStarted(w, "app variables", jobID, site.ID, err)
}

// POST /api/v1/sites/{id}/app/install {build} — install the packages, run
// the build script if asked, restart. 202 {job_id}.
func (s *server) handleInstallApp(w http.ResponseWriter, r *http.Request) {
	site, ok := s.loadSite(w, r)
	if !ok {
		return
	}
	var req struct {
		Build bool `json:"build"`
	}
	if !decodeJSON(w, r, &req) {
		return
	}
	jobID, err := s.sites.InstallApp(r.Context(), actorOf(r), site, req.Build)
	s.jobStarted(w, "install packages", jobID, site.ID, err)
}

// PUT /api/v1/sites/{id}/app/source {repo, branch, subdir, output, setup} —
// where Deploy takes the site from. Returns the site.
func (s *server) handleSetAppSource(w http.ResponseWriter, r *http.Request) {
	site, ok := s.loadSite(w, r)
	if !ok {
		return
	}
	var req sites.SourceFields
	if !decodeJSON(w, r, &req) {
		return
	}
	if err := s.sites.SetSource(r.Context(), site, req); err != nil {
		s.writeSiteError(w, "app source", err)
		return
	}
	s.auditPanel(r, "site.source_set", map[string]any{"domain": site.Domain, "repo": req.Repo, "branch": req.Branch, "subdir": req.Subdir})
	if site, ok = s.loadSite(w, r); ok {
		writeJSON(w, http.StatusOK, site)
	}
}

// POST /api/v1/sites/{id}/app/deploy-key — {public_key}, made if needed.
func (s *server) handleDeployKey(w http.ResponseWriter, r *http.Request) {
	site, ok := s.loadSite(w, r)
	if !ok {
		return
	}
	key, err := s.sites.DeployKey(r.Context(), actorOf(r), site)
	if err != nil {
		s.writeSiteError(w, "deploy key", err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"public_key": key})
}

// POST /api/v1/sites/{id}/app/deploy — fetch, build, put live. 202 {job_id}.
func (s *server) handleDeploy(w http.ResponseWriter, r *http.Request) {
	site, ok := s.loadSite(w, r)
	if !ok {
		return
	}
	jobID, err := s.sites.Deploy(r.Context(), actorOf(r), site)
	s.jobStarted(w, "deploy", jobID, site.ID, err)
}

// POST /api/v1/sites/{id}/app/rollback — the previous version again. 202 {job_id}.
func (s *server) handleRollBack(w http.ResponseWriter, r *http.Request) {
	site, ok := s.loadSite(w, r)
	if !ok {
		return
	}
	jobID, err := s.sites.RollBack(r.Context(), actorOf(r), site)
	s.jobStarted(w, "roll back", jobID, site.ID, err)
}

// POST /api/v1/sites/{id}/app/{op} — start | stop | restart | update. 202 {job_id}.
func (s *server) handleControlApp(w http.ResponseWriter, r *http.Request) {
	site, ok := s.loadSite(w, r)
	if !ok {
		return
	}
	jobID, err := s.sites.ControlApp(r.Context(), actorOf(r), site, r.PathValue("op"))
	s.jobStarted(w, "app control", jobID, site.ID, err)
}

// POST /api/v1/sites/{id}/unpack?area= {path, to} — unpack a .zip in the
// site's folder. 202 {job_id}.
func (s *server) handleUnpack(w http.ResponseWriter, r *http.Request) {
	site, ok := s.fsSite(w, r, true)
	if !ok {
		return
	}
	var req struct {
		Path string `json:"path"`
		To   string `json:"to"`
	}
	if !decodeJSON(w, r, &req) {
		return
	}
	jobID, err := s.sites.Unpack(r.Context(), actorOf(r), site, fsBase(site, r), req.Path, req.To)
	s.jobStarted(w, "unpack", jobID, site.ID, err)
}

// jobStarted answers a request that starts a job for a site.
func (s *server) jobStarted(w http.ResponseWriter, what, jobID string, siteID int64, err error) {
	if err != nil {
		s.writeSiteError(w, what, err)
		return
	}
	writeJSON(w, http.StatusAccepted, map[string]any{"job_id": jobID, "site_id": siteID})
}
