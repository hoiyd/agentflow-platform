package httpapi

import (
	"errors"
	"net/http"
	"strings"

	"agentflow-platform/apps/api/internal/domain"
	"agentflow-platform/apps/api/internal/store"
	"agentflow-platform/apps/api/internal/tool/availability"
	"agentflow-platform/apps/api/internal/tool/reconciliation"
)

const maxToolEffectCommandBytes = 64 << 10

func (h *Handler) listToolEffects(w http.ResponseWriter, r *http.Request) {
	runID := strings.TrimSpace(r.PathValue("id"))
	if runID == "" {
		writeError(w, http.StatusBadRequest, "run id is required")
		return
	}
	scoped := h.scopedStore(r)
	if _, ok := requireRun(w, r, scoped, runID); !ok {
		return
	}
	status := domain.ToolEffectStatus(strings.TrimSpace(r.URL.Query().Get("status")))
	if status != "" && !reconciliation.ValidToolEffectStatus(status) {
		writeError(w, http.StatusBadRequest, "invalid tool effect status")
		return
	}
	toolName := strings.TrimSpace(r.URL.Query().Get("tool"))
	if len(toolName) > 128 {
		writeError(w, http.StatusBadRequest, "tool filter is too large")
		return
	}
	records, err := scoped.ListToolEffects(runID)
	if err != nil {
		writeToolEffectFailure(w, r, err)
		return
	}
	filtered := records[:0]
	for _, record := range records {
		if (status == "" || record.Status == status) && (toolName == "" || record.ToolName == toolName) {
			filtered = append(filtered, record)
		}
	}
	catalog, err := h.tools.CatalogForWorkspace(workspaceIDFromRequest(r))
	if err != nil {
		writeFailure(w, r, http.StatusInternalServerError, err)
		return
	}
	catalog, _, err = availability.Resolve(h.store, workspaceIDFromRequest(r), catalog)
	if err != nil {
		writeFailure(w, r, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"run_id": runID, "effects": reconciliation.NewToolEffectViews(catalog, filtered)})
}

func (h *Handler) reconcileToolEffect(w http.ResponseWriter, r *http.Request) {
	runID := strings.TrimSpace(r.PathValue("id"))
	idempotencyKey := strings.TrimSpace(r.PathValue("idempotency_key"))
	if runID == "" || idempotencyKey == "" || len(idempotencyKey) > 256 {
		writeError(w, http.StatusBadRequest, "valid run id and idempotency key are required")
		return
	}
	var command reconciliation.ToolEffectReconciliationCommand
	if !decodeCommand(w, r, maxToolEffectCommandBytes, &command, "invalid reconciliation command") {
		return
	}
	scoped := h.scopedStore(r)
	run, ok := requireRun(w, r, scoped, runID)
	if !ok {
		return
	}
	catalog, err := h.tools.CatalogForWorkspace(workspaceIDFromRequest(r))
	if err != nil {
		writeFailure(w, r, http.StatusInternalServerError, err)
		return
	}
	// Recovery callbacks execute Tools too. Manual confirmations remain possible,
	// but retry/compensation cannot bypass current Workspace or service grants.
	catalog, _, err = availability.Resolve(h.store, run.WorkspaceID, catalog)
	if err != nil {
		writeFailure(w, r, http.StatusInternalServerError, err)
		return
	}
	if command.Action == domain.ToolEffectCompensate || command.Action == domain.ToolEffectVerifyCompensation {
		command.Actor = workspaceOwner(r)
	}
	outcome, err := reconciliation.ReconcileToolEffect(r.Context(), catalog, scoped, run, idempotencyKey, command)
	if err != nil {
		writeToolEffectFailure(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, outcome)
}

func writeToolEffectFailure(w http.ResponseWriter, r *http.Request, err error) {
	var reconciliationError *reconciliation.ReconciliationError
	switch {
	case store.IsNotFound(err):
		writeFailure(w, r, http.StatusNotFound, err)
	case store.IsToolEffectConflict(err):
		writeFailure(w, r, http.StatusConflict, err)
	case errors.As(err, &reconciliationError):
		switch reconciliationError.Code {
		case reconciliation.ReconciliationNotFound:
			writeFailure(w, r, http.StatusNotFound, err)
		case reconciliation.ReconciliationConflict, reconciliation.ReconciliationUnavailable, reconciliation.ReconciliationMismatch:
			writeFailure(w, r, http.StatusConflict, err)
		default:
			writeFailure(w, r, http.StatusBadRequest, err)
		}
	default:
		writeFailure(w, r, http.StatusInternalServerError, err)
	}
}
