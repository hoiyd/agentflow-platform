package agent

import (
	"strings"

	"agentflow-platform/apps/api/internal/domain"
	"agentflow-platform/apps/api/internal/tool"
)

// RoutingEvaluationInput is the narrow offline-evaluation entry point for the
// production Agent selection policy. ModelResponse and ModelError are mutually
// exclusive and are only used when RouterMode is auto.
type RoutingEvaluationInput struct {
	Agents        []domain.Agent
	Catalog       *tool.Catalog
	Task          string
	Plan          string
	Requirements  domain.AgentRoutingRequirements
	RouterMode    string
	ModelResponse string
	ModelError    error
}

const AgentRoutingPromptRevision = "agent-router-json-v1"

type RoutingEvaluationCandidate struct {
	AgentID             string   `json:"agent_id"`
	Eligible            bool     `json:"eligible"`
	Score               int      `json:"score"`
	ExclusionReasons    []string `json:"exclusion_reasons,omitempty"`
	RequirementCoverage float64  `json:"requirement_coverage"`
}

type RoutingEvaluationResult struct {
	Outcome             string                       `json:"outcome"`
	SelectedAgentID     string                       `json:"selected_agent_id,omitempty"`
	ProposedAgentID     string                       `json:"proposed_agent_id,omitempty"`
	Mode                string                       `json:"mode"`
	Reason              string                       `json:"reason"`
	FailureCode         string                       `json:"failure_code,omitempty"`
	FallbackReasonCode  string                       `json:"fallback_reason_code,omitempty"`
	InvalidResponse     bool                         `json:"invalid_response"`
	TopScore            int                          `json:"top_score"`
	RunnerUpScore       int                          `json:"runner_up_score"`
	ScoreMargin         int                          `json:"score_margin"`
	Confidence          float64                      `json:"confidence"`
	RequirementCoverage float64                      `json:"requirement_coverage"`
	ThresholdSource     string                       `json:"threshold_source,omitempty"`
	Candidates          []RoutingEvaluationCandidate `json:"candidates"`
}

// AgentRoutingPrompts returns the exact prompts used by the production LLM
// Router after hard eligibility filtering.
func AgentRoutingPrompts(task, plan string, requirements domain.AgentRoutingRequirements, agents []domain.Agent) (string, string) {
	return routerSystemPrompt(), routerUserPrompt(task, plan, requirements, agents)
}

// EvaluateAgentRouting runs the same policy primitives as production without
// creating runtime Runs, stages, or events.
func EvaluateAgentRouting(input RoutingEvaluationInput) RoutingEvaluationResult {
	return input.Prepare().Evaluate(input.ModelResponse, input.ModelError)
}

func (input RoutingEvaluationInput) Prepare() workerRoute {
	return prepareWorkerRoute(input.Agents, input.Catalog, input.Task, input.Plan, NormalizeRouterMode(input.RouterMode), input.Requirements)
}

// The evaluation prompt describes the original candidates, before tool filtering.
func (r workerRoute) EvaluationAgents() []domain.Agent {
	agents := make([]domain.Agent, 0, len(r.eligible))
	for _, candidate := range r.eligibility {
		if candidate.Eligible {
			agents = append(agents, candidate.Agent)
		}
	}
	return agents
}

func (r workerRoute) Evaluate(response string, modelErr error) RoutingEvaluationResult {
	decision, err := r.selectWorker(true, response, modelErr)
	gate := decision.Gate
	result := RoutingEvaluationResult{
		Outcome: decision.Outcome, Mode: decision.Mode, Reason: decision.Reason,
		FailureCode: decision.FailureCode, FallbackReasonCode: decision.FallbackReasonCode,
		SelectedAgentID: decision.Agent.ID, ProposedAgentID: gate.ProposedAgentID,
		TopScore: gate.TopScore, RunnerUpScore: gate.RunnerUpScore, ScoreMargin: gate.ScoreMargin,
		Confidence: decision.Confidence, RequirementCoverage: gate.RequirementCoverage, ThresholdSource: gate.ThresholdSource,
		InvalidResponse: decision.InvalidResponse, Candidates: []RoutingEvaluationCandidate{},
	}
	if err != nil && gate.ThresholdSource == "" {
		result.RequirementCoverage = selectedRequirementCoverage("", r.eligibility)
		if len(r.conflicts) > 0 {
			result.Reason = "conflicting tools: " + strings.Join(r.conflicts, ", ")
		} else if len(r.eligible) > 0 {
			result.Reason = err.Error()
		}
	}
	scores := make(map[string]int, len(decision.Scores))
	for _, score := range decision.Scores {
		scores[score.Agent.ID] = score.Score
	}
	for _, candidate := range r.eligibility {
		result.Candidates = append(result.Candidates, RoutingEvaluationCandidate{
			AgentID: candidate.Agent.ID, Eligible: candidate.Eligible, Score: scores[candidate.Agent.ID],
			ExclusionReasons: append([]string(nil), candidate.ExclusionReasons...), RequirementCoverage: candidate.RequirementCoverage,
		})
	}
	return result
}
