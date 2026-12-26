package api

import "net/http"

// GET /api/v1/sites/{id}/laravel-admin — {filament}.
func (s *server) handleLaravelAdmin(w http.ResponseWriter, r *http.Request) {
	site, ok := s.loadSite(w, r)
	if !ok {
		return
	}
	state, err := s.sites.LaravelAdmin(r.Context(), actorOf(r), site)
	if err != nil {
		s.writeSiteError(w, "laravel admin", err)
		return
	}
	writeJSON(w, http.StatusOK, state)
}

// POST /api/v1/sites/{id}/laravel-admin {name, email} — create a user for the
// site's Filament panel. The password is in this answer only.
func (s *server) handleCreateLaravelAdmin(w http.ResponseWriter, r *http.Request) {
	site, ok := s.loadSite(w, r)
	if !ok {
		return
	}
	var req struct {
		Name  string `json:"name"`
		Email string `json:"email"`
	}
	if !decodeJSON(w, r, &req) {
		return
	}
	user, err := s.sites.CreateLaravelAdmin(r.Context(), actorOf(r), site, req.Name, req.Email)
	if err != nil {
		s.writeSiteError(w, "create laravel admin", err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusCreated, map[string]any{
		"allowed": user.Allowed, "url": user.URL, "model_file": user.ModelFile,
		"secrets": map[string]string{"admin_email": user.Email, "admin_password": user.Password},
	})
}
