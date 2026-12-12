package agent

import (
	"context"
	"fmt"
	"log"
	"strings"

	"agentflow-platform/apps/api/internal/domain"
	"agentflow-platform/apps/api/internal/failure"
	"agentflow-platform/apps/api/internal/store"
)

const (
	ChatModeSingle     = "single"
	ChatModeMultiAgent = "multi_agent"
	ChatModeAutonomous = "autonomous"
	RouterModeAuto     = "auto"
	RouterModeQuery    = "query_match"

	AgentSelectionOutcomeSelected     = "selected"
	AgentSelectionOutcomeNoEligible   = "no_eligible_agent"
	AgentSelectionOutcomeNoSuitable   = "no_suitable_agent"
	AgentSelectionOutcomeRouterFailed = "router_failed"
)

var ErrNoEligibleAgent = failure.New(failure.Definition{
	Message: "no eligible worker agent is available",
	Info: failure.Info{
		Code: "agent_route_no_eligible_candidate", Source: "agent_router",
		Category: failure.CategoryValidation, Retryable: false,
	},
})

var ErrNoSuitableAgent = failure.New(failure.Definition{
	Message: "no suitable worker agent matched the task",
	Info: failure.Info{
		Code: "agent_route_no_suitable_candidate", Source: "agent_router",
		Category: failure.CategoryValidation, Retryable: false,
	},
})

var ErrInvalidRoutingRequirements = failure.New(failure.Definition{
	Message: "routing requirements are invalid",
	Info: failure.Info{
		Code: "agent_route_requirements_invalid", Source: "agent_router",
		Category: failure.CategoryValidation, Retryable: false,
	},
})

var ErrAgentRouteResponseInvalid = failure.New(failure.Definition{
	Message: "agent router returned an invalid selection",
	Info: failure.Info{
		Code: "agent_route_response_invalid", Source: "agent_router",
		Category: failure.CategoryExecution, Retryable: true,
	},
})

type PreparedCollaborationRun struct {
	WorkerAgent domain.Agent
	Run         domain.Run
}

type AutonomousProgress struct {
	Iteration         int
	MaxIterations     int
	ElapsedSeconds    int
	MaxRuntimeSeconds int
	OutputChars       int
	MaxOutputChars    int
	ToolCalls         int
	MaxToolCalls      int
	StopReason        string
}

func (r *Runtime) PrepareCollaborationRunWithContract(ctx context.Context, agentID string, conversationID string, contract *domain.CompletionContract) (PreparedCollaborationRun, error) {
	agent, err := r.resolveAgent(agentID, conversationID)
	if err != nil {
		return PreparedCollaborationRun{}, err
	}

	agents, err := r.store.ListAgentsByWorkspace(agent.WorkspaceID)
	if err != nil {
		return PreparedCollaborationRun{}, err
	}
	// Templates are a fallback, not duplicate candidates competing with the
	// Workspace's configured copies under identical routing hints.
	owned := []domain.Agent{}
	for _, candidate := range agents {
		if !candidate.IsTemplate {
			owned = append(owned, candidate)
		}
	}
	if len(owned) > 0 {
		agents = owned
	}
	prepared, err := r.prepareRun(ctx, ChatModeMultiAgent, agent, agents, conversationID, contract)
	if err != nil {
		return PreparedCollaborationRun{}, err
	}
	log.Printf("collaboration_prepare run_id=%s initial_agent_id=%s requested_agent_id=%q", prepared.Run.ID, prepared.Agent.ID, strings.TrimSpace(agentID))
	return PreparedCollaborationRun{WorkerAgent: prepared.Agent, Run: prepared.Run}, nil
}

func (r *Runtime) RunCollaboration(ctx context.Context, prepared PreparedCollaborationRun, task string) (<-chan domain.RunEvent, <-chan error) {
	return streamRunEvents(func(events chan<- domain.RunEvent) error {
		executionCtx, releaseCancellation := r.bindRunCancellation(ctx, prepared.Run.ID)
		defer releaseCancellation()

		_, err := r.runCollaborationStep(executionCtx, events, prepared, "planner", "", plannerPrompt(), task, userInputRetrievalQuery(task))
		if err != nil {
			return err
		}
		_, err = r.transitionRun(prepared.Run, domain.RunWaitingForUser, domain.EventRunWaitingForUser, "", nil)
		return err
	})
}

func (r *Runtime) ContinueCollaboration(ctx context.Context, runID string, plan string, requirements domain.AgentRoutingRequirements) (<-chan domain.RunEvent, <-chan error) {
	requirements = domain.NormalizeAgentRoutingRequirements(requirements)
	return streamRunEvents(func(events chan<- domain.RunEvent) error {
		run, ok, err := r.store.GetRun(strings.TrimSpace(runID))
		if err != nil {
			return rejectRecovery(err)
		}
		if !ok {
			return rejectRecovery(store.ErrNotFound("run"))
		}
		if run.Status != domain.RunWaitingForUser {
			return rejectRecovery(fmt.Errorf("run is not waiting for user input"))
		}
		executionCtx, releaseCancellation := r.bindRunCancellation(ctx, run.ID)
		defer releaseCancellation()

		restored, err := r.restoreRuntime(run)
		if err != nil {
			return rejectRecovery(err)
		}
		if restored.mode != ChatModeMultiAgent {
			return rejectRecovery(fmt.Errorf("run %s uses %q mode, not %q", run.ID, restored.mode, ChatModeMultiAgent))
		}
		agents := restored.candidateAgents
		if len(agents) == 0 {
			return rejectRecovery(store.ErrNotFound("agent"))
		}

		steps, err := r.store.ListCollaborationSteps(run.ID)
		if err != nil {
			return rejectRecovery(err)
		}
		plannerStep, ok := findCollaborationStep(steps, "planner")
		if !ok {
			return rejectRecovery(fmt.Errorf("planner step not found"))
		}
		plan = strings.TrimSpace(plan)
		if plan == "" {
			plan = plannerStep.Output
		}
		task := plannerStep.Input
		task, err = r.taskWithClarifications(run.ID, task)
		if err != nil {
			return rejectRecovery(err)
		}
		run, err = r.transitionRun(run, domain.RunRunning, domain.EventRunResumed, "", nil)
		if err != nil {
			return err
		}
		updatedPlan, err := r.store.UpdateCollaborationStepOutput(plannerStep.ID, plan)
		if err != nil {
			return err
		}
		_ = r.runEventSink().Publish(executionCtx, domain.RunEvent{
			Type: domain.EventRunProgress, RunID: run.ID, ConversationID: run.ConversationID,
			StageID: updatedPlan.ID, Payload: map[string]any{"kind": "plan_approved", "plan": updatedPlan.Output},
		})
		events <- liveStageEvent(updatedPlan)
		route, routeErr := r.routeWorkerAgent(executionCtx, run.ID, restored, agents, task, plan, requirements)
		routerInput := fmt.Sprintf("User task:\n%s\n\nApproved plan:\n%s\n\nRouting requirements:\n%s\n\nCandidate agents:\n%s", task, plan, formatRoutingRequirements(requirements), formatCandidateAgents(agents))
		routerStatus := domain.CollaborationStepCompleted
		routerKind := domain.EventStageCompleted
		routerError := ""
		if routeErr != nil {
			routerStatus = domain.CollaborationStepFailed
			routerKind = domain.EventStageFailed
			routerError = routeErr.Error()
		}
		routerStep, err := r.store.CreateCollaborationStep(domain.CollaborationStep{
			RunID:          run.ID,
			ConversationID: run.ConversationID,
			Role:           "router",
			AgentID:        route.Agent.ID,
			Status:         routerStatus,
			Input:          routerInput,
			Output:         route.Output(),
			Error:          routerError,
		})
		if err != nil {
			return err
		}
		if err := r.publishStage(executionCtx, routerStep, routerKind); err != nil {
			return err
		}
		if err := r.publishAgentSelection(executionCtx, run, routerStep.ID, route); err != nil {
			return err
		}
		events <- liveStageEvent(routerStep)
		if routeErr != nil {
			return routeErr
		}
		run, err = r.store.UpdateRunAgent(run.ID, route.Agent.ID)
		if err != nil {
			return err
		}
		events <- liveRunEvent(run)
		log.Printf("collaboration_router_decision run_id=%s router_mode=%s selected_agent_id=%s selected_agent_name=%q score=%d confidence=%.2f reason=%q", run.ID, route.Mode, route.Agent.ID, route.Agent.Name, route.Score, route.Confidence, route.Reason)

		prepared := PreparedCollaborationRun{WorkerAgent: route.Agent, Run: run}
		return r.runCollaborationTail(executionCtx, events, prepared, restored.catalog, task, plan, route.Reason, nil)
	})
}

func NormalizeChatMode(mode string) string {
	switch strings.TrimSpace(mode) {
	case "", ChatModeSingle:
		return ChatModeSingle
	case ChatModeMultiAgent:
		return ChatModeMultiAgent
	case ChatModeAutonomous:
		return ChatModeAutonomous
	default:
		return ChatModeSingle
	}
}

func NormalizeRouterMode(mode string) string {
	switch strings.ToLower(strings.TrimSpace(mode)) {
	case RouterModeQuery:
		return RouterModeQuery
	default:
		return RouterModeAuto
	}
}
