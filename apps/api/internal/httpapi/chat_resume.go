package httpapi

import (
	"encoding/json"
	"net/http"
	"strings"

	"agentflow-platform/apps/api/app/runcommands"
	"agentflow-platform/apps/api/internal/apicontract"
)

func (h *Handler) continueRun(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimSpace(strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, "/api/runs/"), "/continue"))
	if id == "" {
		writeError(w, http.StatusBadRequest, "run id is required")
		return
	}
	if _, ok := requireRun(w, r, h.scopedStore(r), id); ok {
		writeError(w, http.StatusConflict, runcommands.ErrRetiredMode.Error())
	}
}

func (h *Handler) resumeRun(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimSpace(strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, "/api/runs/"), "/resume"))
	if id == "" {
		writeError(w, http.StatusBadRequest, "run id is required")
		return
	}
	var req apicontract.ResumeRunRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid json body")
		return
	}
	if rejectCredentialContent(w, r, req) {
		return
	}
	h.executeRunCommand(w, r, func(observer runcommands.Observer) error {
		return h.runCommands().Resume(r.Context(), commandScope(r, workspaceIDFromRequest(r)), id, req.UserInput, observer)
	})
}
