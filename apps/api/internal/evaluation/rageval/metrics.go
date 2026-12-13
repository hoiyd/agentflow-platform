package rageval

import (
	"agentflow-platform/apps/api/internal/evaluation/evalreport"
	"cmp"
	"slices"
)

func summarizeSplits(samples []Sample) map[string]Summary {
	grouped := map[string][]Sample{}
	for _, sample := range samples {
		grouped[sample.Split] = append(grouped[sample.Split], sample)
	}
	summaries := make(map[string]Summary, len(grouped))
	for split, items := range grouped {
		summaries[split], _ = summarize(items)
	}
	return summaries
}

func evaluationSplit(tags []string) string {
	if slices.Contains(tags, "calibration") {
		return "calibration"
	}
	if slices.Contains(tags, "holdout") {
		return "holdout"
	}
	return "unspecified"
}

func summarize(samples []Sample) (Summary, evalreport.Gate) {
	summary := Summary{Samples: len(samples)}
	failures := []string{}
	var noAnswerTP, noAnswerFP, noAnswerFN int
	var expectedSources, matchedSources int
	for _, sample := range samples {
		if sample.Classification == "gating" {
			summary.GatingSamples++
			if !sample.Passed || sample.Status != "completed" {
				reason := cmp.Or(sample.ErrorCode, sample.FailureReason, sample.Status)
				failures = append(failures, sample.CaseID+": "+reason)
			}
		}
		if sample.Answerable {
			summary.AnswerableSamples++
		}
		if sample.Evidence != nil {
			expectedSources += sample.Evidence.ExpectedSources
			if sample.Status == "completed" {
				matchedSources += sample.Evidence.MatchedSources
			}
		}
		if sample.PredictedNoAnswer && !sample.Answerable {
			noAnswerTP++
		}
		if sample.PredictedNoAnswer && sample.Answerable {
			noAnswerFP++
		}
		if !sample.PredictedNoAnswer && !sample.Answerable {
			noAnswerFN++
		}
		switch sample.Status {
		case "not_evaluated":
			summary.NotEvaluated++
			continue
		case "failed":
			summary.Failed++
			continue
		}
		summary.Evaluated++
		if sample.Passed {
			summary.Passed++
		} else {
			summary.Failed++
		}
		summary.LeakCount += sample.LeakCount
		if sample.Evidence != nil {
			summary.ContextLeakCount += sample.Evidence.ContextLeakCount
		}
		summary.BlockedCandidates += sample.BlockedCandidates
		summary.MeanLatencyMS += float64(sample.LatencyMS)
		if sample.Answerable {
			summary.MRR += sample.ReciprocalRank
			summary.NDCG += sample.NDCG
			if sample.HitAt1 {
				summary.HitAt1++
			}
			if sample.HitAt3 {
				summary.HitAt3++
			}
			if sample.HitAt5 {
				summary.HitAt5++
			}
		}
	}
	if summary.AnswerableSamples > 0 {
		denominator := float64(summary.AnswerableSamples)
		summary.HitAt1 /= denominator
		summary.HitAt3 /= denominator
		summary.HitAt5 /= denominator
		summary.MRR /= denominator
		summary.NDCG /= denominator
	}
	if expectedSources > 0 {
		value := float64(matchedSources) / float64(expectedSources)
		summary.EligibleSourceRecall = &value
	}
	if summary.Evaluated > 0 {
		summary.MeanLatencyMS /= float64(summary.Evaluated)
	}
	if denominator := noAnswerTP + noAnswerFP; denominator > 0 {
		value := float64(noAnswerTP) / float64(denominator)
		summary.NoAnswerPrecision = &value
	}
	if denominator := noAnswerTP + noAnswerFN; denominator > 0 {
		value := float64(noAnswerTP) / float64(denominator)
		summary.NoAnswerRecall = &value
	}
	summary.GatingFailures = len(failures)
	return summary, evalreport.DatasetGate(summary.GatingSamples, failures)
}
