package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"strings"
	"time"

	"agentflow-platform/apps/api/internal/credential"
	"agentflow-platform/apps/api/internal/evaluation/evalreport"
	"agentflow-platform/apps/api/internal/evaluation/tooleval"
	"agentflow-platform/apps/api/internal/inference/openai"
)

func runTool(ctx context.Context, args []string, out, stderr io.Writer) int {
	flags := flag.NewFlagSet("eval tool", flag.ContinueOnError)
	flags.SetOutput(stderr)
	var opts tooleval.FileSkillOptions
	profile := flags.String("profile", "artifact", "task profile: artifact, file_skill or knowledge")
	flags.StringVar(&opts.DatabaseURL, "database-url", "", "dedicated Postgres test database URL with CREATEDB privileges")
	flags.StringVar(&opts.DatasetPath, "dataset", "", "versioned file-skill-task-v1 JSON dataset")
	flags.StringVar(&opts.SkillDirectory, "skill-dir", "", "trusted directory containing the synthetic method package")
	flags.StringVar(&opts.CredentialEnvironment, "credential-env", "OPENAI_API_KEY", "environment variable containing the model credential")
	flags.StringVar(&opts.EvidenceMode, "evidence-mode", "live_model", "live_model or deterministic_http_fixture")
	flags.IntVar(&opts.SampleCalls, "sample-max-model-calls", 12, "per-Run logical model-call ceiling")
	flags.IntVar(&opts.SampleTokens, "sample-max-tokens", 60000, "per-Run reserved and consumed token ceiling")
	flags.IntVar(&opts.MaxExtraRequests, "max-extra-model-requests", 3, "candidate allowed physical requests above its baseline")
	suiteTimeout := flags.Duration("suite-timeout", 5*time.Minute, "total profile deadline, at most 10m")
	flags.Float64Var(&opts.MaxTokenRatio, "max-token-ratio", 2, "candidate/baseline token ratio allowed by rollout gate")
	live := flags.Bool("live", false, "explicitly authorize model API requests")
	flags.StringVar(&opts.Model, "model", "", "required model ID")
	flags.StringVar(&opts.BaseURL, "base-url", "https://api.openai.com/v1", "OpenAI-compatible base URL")
	flags.IntVar(&opts.Trials, "trials", 1, "repetitions per task and arm (1-20)")
	flags.IntVar(&opts.MaxRequests, "max-model-calls", 0, "required total suite model-call budget")
	flags.IntVar(&opts.MaxTokens, "max-total-tokens", 0, "required total suite token budget")
	timeout := flags.Duration("timeout", 60*time.Second, "deadline per sample, at most 5m")
	enforce := flags.Bool("enforce", false, "exit 1 if the selected profile's rollout gate fails")
	if flags.Parse(args) != nil {
		return 2
	}
	// Reject explicitly supplied flags even when their values equal the defaults.
	var fileOnly, hosted bool
	flags.Visit(func(f *flag.Flag) {
		switch f.Name {
		case "profile", "live", "model", "base-url", "trials", "max-model-calls", "max-total-tokens", "timeout", "enforce":
		case "dataset", "skill-dir", "max-token-ratio", "max-extra-model-requests":
			fileOnly = true
		default:
			hosted = true
		}
	})
	authorized := *live && flags.NArg() == 0
	opts.TimeoutMS, opts.SuiteTimeoutMS = timeout.Milliseconds(), suiteTimeout.Milliseconds()
	switch *profile {
	case "file_skill":
		if !authorized {
			fmt.Fprintln(stderr, "file_skill requires --live and explicit target, database, dataset, Skill directory and positive suite budgets")
			return 2
		}
		opts.Revision = evalreport.GitRevision(ctx)
		report, err := tooleval.RunFileSkill(ctx, opts)
		return finishToolReport(out, stderr, report, report.SchemaVersion, err, *enforce && !report.Gate.Passed,
			"file_skill: samples=%d physical_requests=%d tokens=%d gate=%t\n", len(report.Samples), report.PhysicalRequests, report.TotalTokens, report.Gate.Passed)
	case "knowledge":
		if fileOnly || !authorized {
			fmt.Fprintln(stderr, "knowledge requires --live and does not accept file/Skill experiment flags")
			return 2
		}
		opts.Revision = evalreport.GitRevision(ctx)
		report, err := tooleval.RunKnowledge(ctx, opts.Options)
		return finishToolReport(out, stderr, report, report.SchemaVersion, err, *enforce && !report.Gate.Passed,
			"knowledge: verified=%d/%d physical_requests=%d tokens=%d gate=%t\n", report.Verified, len(report.Samples), report.PhysicalRequests, report.TotalTokens, report.Gate.Passed)
	case "artifact":
		if fileOnly || hosted {
			fmt.Fprintln(stderr, "file/Skill experiment flags require --profile file_skill")
			return 2
		}
		key := credential.FromEnvironment("OPENAI_API_KEY")
		if !authorized || strings.TrimSpace(opts.Model) == "" || !key.Available() {
			fmt.Fprintln(stderr, "Requires --live, --model, OPENAI_API_KEY and explicit positive budgets. Offline: go test ./internal/evaluation/tooleval")
			return 2
		}
		client := openai.NewClientWithTimeout(key.Reveal(), opts.BaseURL, opts.Model, *timeout)
		report, err := tooleval.Run(ctx, client, tooleval.Options{Trials: opts.Trials, MaxModelCalls: opts.MaxRequests,
			MaxTotalTokens: opts.MaxTokens, Timeout: *timeout, Revision: evalreport.GitRevision(ctx)})
		if err != nil {
			fmt.Fprintln(stderr, err)
			return 2
		}
		return finishArtifactReport(out, stderr, report, *enforce)
	default:
		fmt.Fprintln(stderr, "unknown Tool task profile")
		return 2
	}
}

func finishToolReport(out, stderr io.Writer, report any, schema string, err error, gateFailed bool, summary string, args ...any) int {
	if err == nil {
		return finishReport(out, stderr, report, gateFailed, summary, args...)
	}
	// Infrastructure errors can still carry evidence from completed samples.
	if schema == "" || writeJSON(out, stderr, report) {
		fmt.Fprintln(stderr, err)
	}
	return 2
}

func finishArtifactReport(out, stderr io.Writer, report tooleval.Report, enforce bool) int {
	if !writeJSON(out, stderr, report) {
		return 2
	}
	for _, arm := range []string{"without_tools", "full_context", "with_tools"} {
		summary := report.Summary[arm]
		fmt.Fprintf(stderr, "%s: verified=%d/%d evaluated=%d tokens=%.1f model_calls=%.1f tool_calls=%.1f latency_ms=%.1f\n",
			arm, summary.Verified, summary.Samples, summary.Evaluated, summary.MeanTokens, summary.MeanModelCalls,
			summary.MeanToolCalls, summary.MeanLatencyMS)
	}
	if enforce && !report.Passed() {
		return 1
	}
	return 0
}
