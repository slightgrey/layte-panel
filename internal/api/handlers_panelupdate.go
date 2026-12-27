package api

import (
	"errors"
	"net/http"

	"github.com/slightgrey/layte-panel/internal/actions"
	"github.com/slightgrey/layte-panel/internal/agent"
)

// writePanelUpdateError shows why a check or update was refused (only admins
// get here, and the messages hold no secrets).
func (s *server) writePanelUpdateError(w http.ResponseWriter, what string, err error) {
	var ae *agent.Error
	if errors.As(err, &ae) {
		switch ae.Code {
		case "update_check_failed", "update_not_started":
			writeError(w, http.StatusBadGateway, ae.Code, ae.Message)
			return
		case "update_running", "update_changed", agent.CodeInvalidParams:
			writeError(w, http.StatusConflict, ae.Code, ae.Message)
			return
		}
	}
	s.writeSiteError(w, what, err)
}

// GET /api/v1/settings/panel-update — installed version, what the last check
// found, and the running or last update. Doesn't contact GitHub.
func (s *server) handlePanelUpdate(w http.ResponseWriter, r *http.Request) {
	var out actions.PanelUpdate
	if err := s.Agent.Call(r.Context(), "panel.update_status", actorOf(r), nil, &out); err != nil {
		s.writePanelUpdateError(w, "panel update status", err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

// POST /api/v1/settings/panel-update/check — ask GitHub for the latest release.
func (s *server) handleCheckPanelUpdate(w http.ResponseWriter, r *http.Request) {
	var out actions.PanelUpdate
	if err := s.Agent.Call(r.Context(), "panel.update_check", actorOf(r), nil, &out); err != nil {
		s.writePanelUpdateError(w, "check for a panel update", err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

// POST /api/v1/settings/panel-update {version} — update to the latest
// release; version is the one the admin saw. Not a job: the update restarts
// this process, so its progress is read with GET above.
func (s *server) handleStartPanelUpdate(w http.ResponseWriter, r *http.Request) {
	var req actions.PanelUpdateParams
	if !decodeJSON(w, r, &req) {
		return
	}
	if err := req.Validate(); err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", err.Error())
		return
	}
	// The restart would cut a running job off half way.
	if s.Jobs.Active() > 0 {
		writeError(w, http.StatusConflict, "busy", "a job is still running (creating a site, a deploy, updates…); update when it's done")
		return
	}
	var out actions.PanelUpdate
	if err := s.Agent.Call(r.Context(), "panel.update", actorOf(r), req, &out); err != nil {
		s.writePanelUpdateError(w, "update the panel", err)
		return
	}
	writeJSON(w, http.StatusAccepted, out)
}
