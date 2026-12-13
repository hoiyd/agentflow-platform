package httpapi

import (
	"encoding/json"
	"net/http"
	"slices"
	"strings"

	"agentflow-platform/apps/api/app/runcompletion"
	"agentflow-platform/apps/api/internal/apicontract"
	"agentflow-platform/apps/api/internal/domain"
	"agentflow-platform/apps/api/internal/store"
	"agentflow-platform/apps/api/internal/tool"
	"agentflow-platform/apps/api/internal/tool/availability"
)

func (h *Handler) listAgents(w http.ResponseWriter, r *http.Request) {
	agents, err := h.scopedStore(r).ListAgents()
	if err != nil {
		writeFailure(w, r, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, agents)
}

func (h *Handler) listSkills(w http.ResponseWriter, r *http.Request) {
	items, err := h.agentRuntime.ListSkills(workspaceIDFromRequest(r))
	if err != nil {
		writeFailure(w, r, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, items)
}

func (h *Handler) createAgent(w http.ResponseWriter, r *http.Request) {
	h.saveAgent(w, r, nil)
}

func (h *Handler) updateAgent(w http.ResponseWriter, r *http.Request) {
	if agent, ok := h.agentFromPath(w, r); ok {
		h.saveAgent(w, r, &agent)
	}
}

func (h *Handler) saveAgent(w http.ResponseWriter, r *http.Request, existing *domain.Agent) {
	var req apicontract.AgentConfigRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid json body")
		return
	}
	agent := domain.Agent{WorkspaceID: workspaceIDFromRequest(r), MemoryEnabled: true, RetrievalEnabled: true}
	if existing != nil {
		if existing.IsTemplate {
			writeError(w, http.StatusForbidden, "Built-in templates are read-only; create a Workspace copy")
			return
		}
		agent = domain.NormalizeAgentConfig(*existing)
	}
	applyAgentConfigRequest(&agent, req)
	if rejectCredentialContent(w, r, req) {
		return
	}
	if err := h.validateWorkspaceAgentTools(r, agent.Tools); err != nil {
		writeFailure(w, r, http.StatusBadRequest, err)
		return
	}
	if len(agent.Skills) > 0 || len(agent.SkillPolicies) > 0 {
		if err := h.agentRuntime.ValidateAgentSkills(agent); err != nil {
			writeFailure(w, r, http.StatusBadRequest, err)
			return
		}
	}
	status := http.StatusCreated
	var err error
	if existing == nil {
		agent, err = h.scopedStore(r).CreateAgent(agent)
	} else {
		status = http.StatusOK
		agent, err = h.scopedStore(r).UpdateAgent(agent)
	}
	if err != nil {
		writeFailure(w, r, http.StatusBadRequest, err)
		return
	}
	writeJSON(w, status, agent)
}

func (h *Handler) agentFromPath(w http.ResponseWriter, r *http.Request) (domain.Agent, bool) {
	id := strings.TrimSpace(strings.TrimPrefix(r.URL.Path, "/api/agents/"))
	if id == "" || ((r.Method == http.MethodDelete || r.Method == http.MethodPatch) && strings.Contains(id, "/")) {
		writeError(w, http.StatusBadRequest, "agent id is required")
		return domain.Agent{}, false
	}
	agent, ok, err := h.scopedStore(r).GetAgent(id)
	if err != nil {
		writeFailure(w, r, http.StatusInternalServerError, err)
		return domain.Agent{}, false
	}
	if !ok || (agent.Archived && r.Method != http.MethodDelete) {
		writeError(w, http.StatusNotFound, "agent not found")
		return domain.Agent{}, false
	}
	return agent, true
}

func (h *Handler) getAgent(w http.ResponseWriter, r *http.Request) {
	if agent, ok := h.agentFromPath(w, r); ok {
		writeJSON(w, http.StatusOK, agent)
	}
}

func (h *Handler) archiveAgent(w http.ResponseWriter, r *http.Request) {
	existing, ok := h.agentFromPath(w, r)
	if !ok {
		return
	}
	if existing.IsTemplate {
		writeError(w, http.StatusForbidden, "Built-in templates are read-only; create a Workspace copy")
		return
	}
	if err := h.scopedStore(r).ArchiveAgent(existing.ID); err != nil {
		status := http.StatusBadRequest
		if store.IsNotFound(err) {
			status = http.StatusNotFound
		}
		writeFailure(w, r, status, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (h *Handler) validateWorkspaceAgentTools(r *http.Request, names []string) error {
	service, err := h.currentToolCatalog(workspaceIDFromRequest(r))
	if err != nil {
		return err
	}
	catalog, _, err := availability.Resolve(h.store, workspaceIDFromRequest(r), service)
	if err != nil {
		return err
	}
	for _, name := range names {
		if err := availability.RequireTool(catalog, strings.TrimSpace(name)); err != nil {
			return err
		}
	}
	return nil
}

func (h *Handler) currentToolCatalog(workspace string) (*tool.Catalog, error) {
	if h.tools != nil {
		return h.tools.CatalogForWorkspace(workspace)
	}
	return tool.DefaultCatalog(), nil
}

func applyAgentConfigRequest(agent *domain.Agent, req apicontract.AgentConfigRequest) {
	if req.Name != nil {
		agent.Name = *req.Name
	}
	if req.Description != nil {
		agent.Description = *req.Description
	}
	if req.SystemPrompt != nil {
		agent.SystemPrompt = *req.SystemPrompt
	}
	if req.RoutingHints != nil {
		agent.RoutingHints = domain.AgentRoutingHints{
			Capabilities: append([]string(nil), req.RoutingHints.Capabilities...),
			TaskExamples: append([]string(nil), req.RoutingHints.TaskExamples...),
			Exclusions:   append([]string(nil), req.RoutingHints.Exclusions...),
		}
	}
	if req.Tools != nil {
		agent.Tools = append([]string(nil), (*req.Tools)...)
	}
	if req.Skills != nil {
		agent.Skills = append([]string(nil), (*req.Skills)...)
		// Removing a binding also removes its policy; omission preserves both.
		for name := range agent.SkillPolicies {
			if !slices.Contains(agent.Skills, name) {
				delete(agent.SkillPolicies, name)
			}
		}
	}
	if req.SkillPolicies != nil {
		agent.SkillPolicies = make(map[string]domain.SkillInvocationPolicy, len(*req.SkillPolicies))
		for name, value := range *req.SkillPolicies {
			agent.SkillPolicies[name] = domain.SkillInvocationPolicy(value)
		}
	}
	if req.MemoryEnabled != nil {
		agent.MemoryEnabled = *req.MemoryEnabled
	}
	if req.RetrievalEnabled != nil {
		agent.RetrievalEnabled = *req.RetrievalEnabled
	}
	agent.Executor = domain.DefaultAgentExecutor
}

func (h *Handler) listRuns(w http.ResponseWriter, r *http.Request) {
	runs, err := h.scopedStore(r).ListRuns()
	if err != nil {
		writeFailure(w, r, http.StatusInternalServerError, err)
		return
	}
	for index := range runs {
		run := &runs[index]
		hideRunSnapshot(run)
	}
	writeJSON(w, http.StatusOK, runs)
}

func requireRun(w http.ResponseWriter, r *http.Request, scoped store.WorkspaceStore, id string) (domain.Run, bool) {
	run, ok, err := scoped.GetRun(id)
	if err != nil {
		writeFailure(w, r, http.StatusInternalServerError, err)
		return domain.Run{}, false
	}
	if !ok {
		writeError(w, http.StatusNotFound, "run not found")
	}
	return run, ok
}

func (h *Handler) getRun(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimSpace(strings.TrimPrefix(r.URL.Path, "/api/runs/"))
	if id == "" {
		writeError(w, http.StatusBadRequest, "run id is required")
		return
	}
	run, ok := requireRun(w, r, h.scopedStore(r), id)
	if !ok {
		return
	}
	hideRunSnapshot(&run)
	writeJSON(w, http.StatusOK, run)
}

func (h *Handler) cancelRun(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimSpace(strings.TrimPrefix(r.URL.Path, "/api/runs/"))
	id = strings.TrimSpace(strings.TrimSuffix(id, "/cancel"))
	if id == "" {
		writeError(w, http.StatusBadRequest, "run id is required")
		return
	}
	if _, ok := requireRun(w, r, h.scopedStore(r), id); !ok {
		return
	}
	run, err := h.agentRuntime.CancelRun(id)
	if err != nil {
		if store.IsNotFound(err) {
			writeError(w, http.StatusNotFound, "run not found")
			return
		}
		writeFailure(w, r, http.StatusInternalServerError, err)
		return
	}
	hideRunSnapshot(&run)
	writeJSON(w, http.StatusOK, run)
}

func (h *Handler) listCollaborationSteps(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimSpace(strings.TrimPrefix(r.URL.Path, "/api/runs/"))
	id = strings.TrimSpace(strings.TrimSuffix(id, "/collaboration_steps"))
	if id == "" {
		writeError(w, http.StatusBadRequest, "run id is required")
		return
	}

	scoped := h.scopedStore(r)
	if _, ok := requireRun(w, r, scoped, id); !ok {
		return
	}

	steps, err := scoped.ListCollaborationSteps(id)
	if err != nil {
		writeFailure(w, r, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, steps)
}

func (h *Handler) getRunReplay(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimSpace(strings.TrimPrefix(r.URL.Path, "/api/runs/"))
	id = strings.TrimSpace(strings.TrimSuffix(id, "/replay"))
	if id == "" {
		writeError(w, http.StatusBadRequest, "run id is required")
		return
	}
	scoped := h.scopedStore(r)
	if _, ok := requireRun(w, r, scoped, id); !ok {
		return
	}

	replay, ok, err := scoped.GetRunReplay(id)
	if err != nil {
		writeFailure(w, r, http.StatusInternalServerError, err)
		return
	}
	if !ok {
		writeError(w, http.StatusNotFound, "run not found")
		return
	}
	if err := h.enrichRunProjection(scoped, &replay); err != nil {
		writeFailure(w, r, http.StatusInternalServerError, err)
		return
	}
	if candidate, err := runcompletion.ReadCandidate(replay.Run, replay.Messages, replay.RunEvents); err == nil {
		replay.Candidate = &domain.RunReplayCandidate{Question: candidate.Question, MessageID: candidate.Message.ID}
	}
	hideRunSnapshot(&replay.Run)
	writeJSON(w, http.StatusOK, replay)
}

func (h *Handler) getRunUsage(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimSpace(strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, "/api/runs/"), "/usage"))
	if id == "" {
		writeError(w, http.StatusBadRequest, "run id is required")
		return
	}
	scoped := h.scopedStore(r)
	if _, ok := requireRun(w, r, scoped, id); !ok {
		return
	}
	ledger, ok, err := scoped.GetRunUsageLedger(id)
	if err != nil {
		writeFailure(w, r, http.StatusInternalServerError, err)
		return
	}
	if !ok {
		writeError(w, http.StatusNotFound, "run not found")
		return
	}
	writeJSON(w, http.StatusOK, ledger)
}
