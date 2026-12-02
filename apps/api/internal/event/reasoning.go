package event

import (
	"agentflow-platform/apps/api/internal/domain"
	"agentflow-platform/apps/api/internal/eventcatalog"
)

// ModelReasoningPayload is a sanitized display copy, never continuation state.
// Text is a bounded replacement, not an answer delta. OutputRecorder commits
// sanitized partial copies separately; this event retains its terminal contract.
type ModelReasoningPayload struct {
	ModelCallID string `json:"model_call_id"`
	Attempt     int    `json:"attempt,omitempty"`
	Format      string `json:"format"`
	Status      string `json:"status"`
	Text        string `json:"text,omitempty"`
	Truncated   bool   `json:"truncated,omitempty"`
}

func (ModelReasoningPayload) supports(t domain.RunEventType) bool {
	return eventcatalog.MatchesPayloadSchema(t, "event.ModelReasoningPayload")
}

// EventType keeps live batches out of durable history without changing the
// shared Turn callback or duplicating this decision in each execution mode.
func (p ModelReasoningPayload) EventType() domain.RunEventType {
	if p.Status == "receiving" && p.Text != "" {
		return domain.EventModelReasoningDelta
	}
	return domain.EventModelReasoning
}
