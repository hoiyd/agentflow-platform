package evalreport

import (
	"context"
	"os/exec"
	"strings"
	"time"
)

const Format = "agentflow-evaluation-report-v1"

func GitRevision(ctx context.Context) string {
	value, err := exec.CommandContext(ctx, "git", "rev-parse", "HEAD").Output()
	if err != nil {
		return "unknown"
	}
	return strings.TrimSpace(string(value))
}

// Identity is the shared provenance envelope for every offline evaluation.
// Domain-specific report schemas remain independent, while their inputs and
// execution identity stay comparable and machine-readable.
type Identity struct {
	ReportFormat   string    `json:"report_format"`
	EvaluationKind string    `json:"evaluation_kind"`
	DatasetID      string    `json:"dataset_id"`
	DatasetVersion string    `json:"dataset_version"`
	DatasetHash    string    `json:"dataset_hash"`
	GitRevision    string    `json:"git_revision"`
	StartedAt      time.Time `json:"started_at"`
	CompletedAt    time.Time `json:"completed_at"`
}

func NormalizeRevision(value string) string {
	if value = strings.TrimSpace(value); value == "" {
		return "unknown"
	}
	return value
}

type Gate struct {
	Passed           bool     `json:"passed"`
	BlockingSamples  int      `json:"blocking_samples"`
	BlockingFailures int      `json:"blocking_failures"`
	Reasons          []string `json:"reasons"`
}

func DatasetGate(blocking int, failures []string) Gate {
	if blocking == 0 {
		return Gate{Reasons: []string{"dataset contains no gating samples"}}
	}
	return Gate{Passed: len(failures) == 0, BlockingSamples: blocking, BlockingFailures: len(failures), Reasons: failures}
}
