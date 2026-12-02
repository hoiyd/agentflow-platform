package event

import (
	"agentflow-platform/apps/api/internal/domain"
	"agentflow-platform/apps/api/internal/eventcatalog"
)

type ToolDiscoveryPayload struct {
	domain.ToolDiscoveryState
}

func (ToolDiscoveryPayload) supports(t domain.RunEventType) bool {
	return eventcatalog.MatchesPayloadSchema(t, "event.ToolDiscoveryPayload")
}
