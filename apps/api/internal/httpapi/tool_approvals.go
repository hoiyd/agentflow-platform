package httpapi

import (
	"errors"
	"net/http"

	"agentflow-platform/apps/api/app/runcommands"
	"agentflow-platform/apps/api/internal/approval"
	"agentflow-platform/apps/api/internal/domain"
	"agentflow-platform/apps/api/internal/store"
)

func approvalStatus(err error) int {
	if errors.Is(err, approval.ErrInvalid) {
		return 400
	}
	if errors.Is(err, approval.ErrConflict) {
		return 409
	}
	if store.IsNotFound(err) {
		return 404
	}
	return 500
}

func (h *Handler) listToolApprovals(w http.ResponseWriter, r *http.Request) {
	if _, ok := requireRun(w, r, h.scopedStore(r), r.PathValue("id")); !ok {
		return
	}
	items, err := h.toolApprovals.ListToolApprovals(r.Context(), workspaceOwner(r), workspaceIDFromRequest(r), r.PathValue("id"))
	if err != nil {
		writeFailure(w, r, approvalStatus(err), err)
		return
	}
	writeJSON(w, 200, items)
}

func (h *Handler) decideToolApproval(w http.ResponseWriter, r *http.Request) {
	if _, ok := requireRun(w, r, h.scopedStore(r), r.PathValue("id")); !ok {
		return
	}
	var input domain.ToolApprovalDecision
	if !decodeCommand(w, r, 2048, &input, "invalid Tool approval decision") {
		return
	}
	item, err := h.toolApprovals.DecideToolApproval(r.Context(), workspaceOwner(r), workspaceIDFromRequest(r), r.PathValue("id"), r.PathValue("approval_id"), input)
	if err == nil && input.Decision != "approve" {
		_, err = h.agentRuntime.CancelRun(r.PathValue("id"))
	}
	if err != nil {
		writeFailure(w, r, approvalStatus(err), err)
		return
	}
	writeJSON(w, 200, item.ToolApproval)
}

func (h *Handler) resumeToolApproval(w http.ResponseWriter, r *http.Request) {
	if _, ok := requireRun(w, r, h.scopedStore(r), r.PathValue("id")); !ok {
		return
	}
	h.executeRunCommand(w, r, func(observer runcommands.Observer) error {
		return h.runCommands().ResumeToolApproval(r.Context(), commandScope(r, workspaceIDFromRequest(r)), r.PathValue("id"), r.PathValue("approval_id"), observer)
	})
}
