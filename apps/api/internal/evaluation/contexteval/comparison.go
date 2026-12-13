package contexteval

import "agentflow-platform/apps/api/internal/evaluation/evalreport"

func Compare(current, baseline Report, singleVariableAblation bool) Comparison {
	result := evalreport.NewComparison(singleVariableAblation)
	result.Require(baseline.ReportFormat == evalreport.Format && baseline.SchemaVersion == SchemaVersion, "report schema differs")
	result.Require(current.DatasetID == baseline.DatasetID && current.DatasetVersion == baseline.DatasetVersion && current.DatasetHash == baseline.DatasetHash, "dataset identity differs")
	result.Require(current.Config.Model == baseline.Config.Model && current.Config.AssemblerVersion == baseline.Config.AssemblerVersion &&
		current.Config.CompactionAlgorithm == baseline.Config.CompactionAlgorithm && current.Config.Assembly == baseline.Config.Assembly, "assembly configuration differs")
	if current.Config.Strategy != baseline.Config.Strategy {
		result.ChangedVariables = append(result.ChangedVariables, "strategy")
	}
	n := len(result.ChangedVariables)
	result.Require(n == 0 || singleVariableAblation && n == 1, "context comparison requires identical inputs or one explicit strategy ablation")
	if !result.Comparable {
		return result
	}
	result.Deltas["required_fact_retention"] = current.Summary.RequiredFactRetention - baseline.Summary.RequiredFactRetention
	result.Deltas["forbidden_leak_rate"] = current.Summary.ForbiddenLeakRate - baseline.Summary.ForbiddenLeakRate
	result.Deltas["mean_input_tokens"] = current.Summary.MeanInputTokens - baseline.Summary.MeanInputTokens
	result.Deltas["mean_irrelevant_context_ratio"] = current.Summary.MeanIrrelevantRatio - baseline.Summary.MeanIrrelevantRatio
	result.RegressIf(current.Summary.GatingFailures > baseline.Summary.GatingFailures, "gating failures increased")
	result.RegressIf(current.Summary.RequiredFactRetention < baseline.Summary.RequiredFactRetention, "required fact retention decreased")
	result.RegressIf(current.Summary.ForbiddenLeakRate > baseline.Summary.ForbiddenLeakRate, "forbidden content leakage increased")
	result.RegressIf(current.Summary.MeanIrrelevantRatio > baseline.Summary.MeanIrrelevantRatio, "irrelevant context ratio increased")
	result.RegressIf(current.Summary.PrefixSetHash != baseline.Summary.PrefixSetHash, "stable prefix changed")
	return result
}

func ApplyComparison(report *Report, baseline Report, singleVariableAblation bool) {
	comparison := Compare(*report, baseline, singleVariableAblation)
	report.Comparison = &comparison
	comparison.ApplyTo(&report.Gate)
}
