package rageval

import (
	"agentflow-platform/apps/api/internal/evaluation/evalreport"
	"agentflow-platform/apps/api/internal/rag"
	"fmt"
	"strings"
)

func Compare(current, baseline Report, singleVariableAblation bool) Comparison {
	comparison := evalreport.NewComparison(singleVariableAblation)
	comparison.Require(baseline.ReportFormat == evalreport.Format && baseline.SchemaVersion == SchemaVersion, "report schema differs")
	comparison.Require(current.EvaluationKind == baseline.EvaluationKind, "evaluation kind differs")
	comparison.Require(current.DatasetID == baseline.DatasetID && current.DatasetVersion == baseline.DatasetVersion && current.DatasetHash == baseline.DatasetHash, "dataset identity differs")
	comparison.Require(current.Corpus == baseline.Corpus, "corpus identity differs")
	comparison.ChangedVariables = changedVariables(current, baseline)
	if len(comparison.ChangedVariables) == 1 && comparison.ChangedVariables[0] == "reranker" {
		comparison.Require(sameCandidateInputs(current.Samples, baseline.Samples), "reranker ablation requires identical recorded candidate inputs; regenerate missing baseline evidence")
	}
	n := len(comparison.ChangedVariables)
	comparison.Require(n == 0 || singleVariableAblation && n == 1, "pipeline comparison requires identical inputs or exactly one explicit ablation variable")
	if !comparison.Comparable {
		return comparison
	}
	comparison.Deltas["hit_at_1"] = current.Summary.HitAt1 - baseline.Summary.HitAt1
	comparison.Deltas["hit_at_3"] = current.Summary.HitAt3 - baseline.Summary.HitAt3
	comparison.Deltas["hit_at_5"] = current.Summary.HitAt5 - baseline.Summary.HitAt5
	comparison.Deltas["mrr"] = current.Summary.MRR - baseline.Summary.MRR
	comparison.Deltas["ndcg"] = current.Summary.NDCG - baseline.Summary.NDCG
	comparison.Deltas["mean_latency_ms"] = current.Summary.MeanLatencyMS - baseline.Summary.MeanLatencyMS
	comparison.Deltas["leak_count"] = float64(current.Summary.LeakCount - baseline.Summary.LeakCount)
	comparison.Deltas["context_leak_count"] = float64(current.Summary.ContextLeakCount - baseline.Summary.ContextLeakCount)
	comparison.RegressIf(current.Summary.GatingFailures > baseline.Summary.GatingFailures, "gating failures increased")
	comparison.RegressIf(current.Summary.MRR < baseline.Summary.MRR, "MRR decreased")
	comparison.RegressIf(current.Summary.NDCG < baseline.Summary.NDCG, "NDCG decreased")
	comparison.RegressIf(current.Summary.LeakCount > baseline.Summary.LeakCount, "forbidden-source leaks increased")
	comparison.RegressIf(current.Summary.ContextLeakCount > baseline.Summary.ContextLeakCount, "out-of-scope Context entries increased")
	return comparison
}

func ApplyComparison(report *Report, baseline Report, singleVariableAblation bool) {
	comparison := Compare(*report, baseline, singleVariableAblation)
	report.Comparison = &comparison
	comparison.ApplyTo(&report.Gate)
}

func changedVariables(current, baseline Report) []string {
	changes := []string{}
	record := func(name string, changed bool) {
		if changed {
			changes = append(changes, name)
		}
	}
	record("top_k", current.Config.TopK != baseline.Config.TopK)
	record("min_similarity", current.Config.MinSimilarity != baseline.Config.MinSimilarity)
	record("minimum_evidence_coverage", current.Config.MinimumEvidenceCoverage != baseline.Config.MinimumEvidenceCoverage)
	record("chunker", current.Config.Chunker != baseline.Config.Chunker)
	record("retrieval_mode", normalizedRetrievalMode(current.Config.RetrievalMode) != normalizedRetrievalMode(baseline.Config.RetrievalMode))
	record("embedding", current.Pipeline.Embedding != baseline.Pipeline.Embedding || embeddingProfileIdentity(current) != embeddingProfileIdentity(baseline))
	record("fusion", current.Pipeline.Fusion != baseline.Pipeline.Fusion)
	record("reranker", current.Pipeline.Reranker != baseline.Pipeline.Reranker)
	currentGate, baselineGate := current.Pipeline.RelevanceGate, baseline.Pipeline.RelevanceGate
	if current.Config.MinimumEvidenceCoverage != baseline.Config.MinimumEvidenceCoverage {
		currentGate.ConfigVersion, baselineGate.ConfigVersion = "", ""
		currentGate.MinimumEvidenceCoverage, baselineGate.MinimumEvidenceCoverage = 0, 0
	}
	record("relevance_gate", currentGate != baselineGate)
	record("security_policy", current.Pipeline.SecurityPolicy != baseline.Pipeline.SecurityPolicy)
	record("eligibility_policy", current.Pipeline.EligibilityPolicy != baseline.Pipeline.EligibilityPolicy)
	return changes
}

func normalizedRetrievalMode(value string) string {
	if strings.TrimSpace(value) == "" {
		return rag.RetrievalModeHybrid
	}
	return strings.TrimSpace(value)
}

func embeddingProfileIdentity(report Report) string {
	name := strings.TrimSpace(report.EmbeddingProfile.Name)
	if name == "" && report.Pipeline.Embedding.Provider == "local" && report.Pipeline.Embedding.Model == "local_hash_embedding" {
		name = EmbeddingProfileHash
	}
	model := strings.TrimSpace(report.EmbeddingProfile.ConfiguredModel)
	if model == "" {
		model = report.Pipeline.Embedding.Model
	}
	dimensions := report.EmbeddingProfile.ConfiguredDimensions
	if dimensions == 0 {
		dimensions = report.Pipeline.Embedding.Dimensions
	}
	return fmt.Sprintf("%s/%s/%d", name, model, dimensions)
}
