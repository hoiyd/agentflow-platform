package httpapi

import (
	"errors"
	"net/http"

	"agentflow-platform/apps/api/app/runcommands"
	"agentflow-platform/apps/api/internal/clarification"
	"agentflow-platform/apps/api/internal/domain"
	"agentflow-platform/apps/api/internal/store"
)

func clarificationStatus(err error) int {
	if errors.Is(err, clarification.ErrInvalid) {
		return http.StatusBadRequest
	}
	if errors.Is(err, clarification.ErrConflict) {
		return http.StatusConflict
	}
	if store.IsNotFound(err) {
		return http.StatusNotFound
	}
	return http.StatusInternalServerError
}

func (h *Handler) listClarifications(w http.ResponseWriter, r *http.Request) {
	if _, ok := requireRun(w, r, h.scopedStore(r), r.PathValue("id")); !ok {
		return
	}
	items, err := h.clarifications.ListClarifications(r.Context(), workspaceOwner(r), workspaceIDFromRequest(r), r.PathValue("id"))
	if err != nil {
		writeFailure(w, r, clarificationStatus(err), err)
		return
	}
	writeJSON(w, 200, items)
}

func (h *Handler) answerClarification(w http.ResponseWriter, r *http.Request) {
	if _, ok := requireRun(w, r, h.scopedStore(r), r.PathValue("id")); !ok {
		return
	}
	var input domain.ClarificationAnswer
	if !decodeCommand(w, r, 16384, &input, "invalid clarification answer") {
		return
	}
	item, err := h.clarifications.AnswerClarification(r.Context(), workspaceOwner(r), workspaceIDFromRequest(r), r.PathValue("id"), r.PathValue("question_id"), input)
	if err != nil {
		writeFailure(w, r, clarificationStatus(err), err)
		return
	}
	writeJSON(w, 200, item)
}

func (h *Handler) resumeClarification(w http.ResponseWriter, r *http.Request) {
	if _, ok := requireRun(w, r, h.scopedStore(r), r.PathValue("id")); !ok {
		return
	}
	h.executeRunCommand(w, r, func(observer runcommands.Observer) error {
		return h.runCommands().ResumeClarification(r.Context(), commandScope(r, workspaceIDFromRequest(r)), r.PathValue("id"), r.PathValue("question_id"), observer)
	})
}

func (h *Handler) withdrawClarification(w http.ResponseWriter, r *http.Request) {
	if _, ok := requireRun(w, r, h.scopedStore(r), r.PathValue("id")); !ok {
		return
	}
	var input struct {
		Version int64 `json:"version"`
	}
	if !decodeCommand(w, r, 1024, &input, "invalid question version") {
		return
	}
	item, err := h.clarifications.WithdrawClarification(r.Context(), workspaceOwner(r), workspaceIDFromRequest(r), r.PathValue("id"), r.PathValue("question_id"), input.Version)
	if err == nil {
		_, err = h.agentRuntime.CancelRun(r.PathValue("id"))
	}
	if err != nil {
		writeFailure(w, r, clarificationStatus(err), err)
		return
	}
	writeJSON(w, 200, item)
}

func (h *Handler) hasBlockingClarification(w http.ResponseWriter, r *http.Request, runID string) bool {
	if h.clarifications == nil {
		return false
	}
	items, err := h.clarifications.ListClarifications(r.Context(), workspaceOwner(r), workspaceIDFromRequest(r), runID)
	if err != nil {
		writeFailure(w, r, 500, err)
		return true
	}
	for _, q := range items {
		if q.Status == "pending" || q.Status == "answered" || q.Status == "expired" {
			writeFailure(w, r, 409, clarification.ErrConflict)
			return true
		}
	}
	return false
}
