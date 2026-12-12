package agent

import (
	"strings"

	"agentflow-platform/apps/api/internal/domain"
	"agentflow-platform/apps/api/internal/event"
)

type RoutingEvaluationPolicy struct {
	ThresholdSource            string  `json:"threshold_source,omitempty"`
	MinimumScore               int     `json:"minimum_score"`
	MinimumScoreMargin         int     `json:"minimum_score_margin"`
	MinimumLLMConfidence       float64 `json:"minimum_llm_confidence"`
	MinimumRequirementCoverage float64 `json:"minimum_requirement_coverage"`
}

func AgentSelectionPolicyEvidence() RoutingEvaluationPolicy {
	// Dataset v1 recommends 4/1, but the production policy intentionally
	// retains these conservative defaults until live evidence is reviewed.
	return RoutingEvaluationPolicy{
		ThresholdSource:            "conservative-safety-baseline-v1",
		MinimumScore:               capabilityHintWeight,
		MinimumScoreMargin:         1,
		MinimumLLMConfidence:       0.5,
		MinimumRequirementCoverage: 1,
	}
}

type routeGateEvidence struct {
	event.AgentSelectionGatePayload
	ReasonCodes []string
}

func applySelectionGate(decision *routeDecision, eligibility []agentEligibility) error {
	policy := AgentSelectionPolicyEvidence()
	evidence := routeGateEvidence{AgentSelectionGatePayload: event.AgentSelectionGatePayload{
		ProposedAgentID: decision.Agent.ID, ThresholdSource: policy.ThresholdSource, MinimumScore: policy.MinimumScore,
		MinimumScoreMargin: policy.MinimumScoreMargin, MinimumLLMConfidence: policy.MinimumLLMConfidence,
		MinimumCoverage: policy.MinimumRequirementCoverage, TopScore: decision.Score,
		Confidence: decision.Confidence, RequirementCoverage: selectedRequirementCoverage(decision.Agent.ID, eligibility),
	}}
	if len(decision.Scores) > 1 {
		evidence.RunnerUpScore = decision.Scores[1].Score
		evidence.ScoreMargin = decision.Score - evidence.RunnerUpScore
	} else {
		evidence.ScoreMargin = decision.Score
	}
	if decision.Score < policy.MinimumScore {
		evidence.ReasonCodes = append(evidence.ReasonCodes, "minimum_score_not_met")
	}
	if len(decision.Scores) > 1 && evidence.ScoreMargin < policy.MinimumScoreMargin {
		evidence.ReasonCodes = append(evidence.ReasonCodes, "minimum_score_margin_not_met")
	}
	if decision.Mode == "llm" && decision.Confidence < policy.MinimumLLMConfidence {
		evidence.ReasonCodes = append(evidence.ReasonCodes, "minimum_llm_confidence_not_met")
	}
	if evidence.RequirementCoverage < policy.MinimumRequirementCoverage {
		evidence.ReasonCodes = append(evidence.ReasonCodes, "minimum_requirement_coverage_not_met")
	}
	decision.Gate = evidence
	if len(evidence.ReasonCodes) == 0 {
		return nil
	}
	decision.Reason = "Selection did not pass policy gates: " + strings.Join(evidence.ReasonCodes, ", ") + "."
	decision.Agent = domain.Agent{}
	return ErrNoSuitableAgent
}

func selectedRequirementCoverage(agentID string, eligibility []agentEligibility) float64 {
	for _, candidate := range eligibility {
		if candidate.Agent.ID == agentID {
			return candidate.RequirementCoverage
		}
	}
	return 0
}
