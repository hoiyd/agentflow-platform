package agent

import (
	"agentflow-platform/apps/api/internal/agent/turn"
	"agentflow-platform/apps/api/internal/domain"
	eventpkg "agentflow-platform/apps/api/internal/event"
)

func liveRunEvent(run domain.Run) domain.RunEvent {
	eventType := domain.EventRunStarted
	switch run.Status {
	case domain.RunWaitingForUser:
		eventType = domain.EventRunWaitingForUser
	case domain.RunCompleted:
		eventType = domain.EventRunCompleted
	case domain.RunFailed, domain.RunFailedRecoverable:
		eventType = domain.EventRunFailed
	case domain.RunCanceling:
		eventType = domain.EventRunCancelRequested
	case domain.RunCanceled:
		eventType = domain.EventRunCanceled
	}
	return domain.RunEvent{Type: eventType, SchemaVersion: domain.CurrentRunEventSchemaVersion, RunID: run.ID,
		ConversationID: run.ConversationID, Payload: map[string]any{"status": run.Status, "agent_id": run.AgentID, "error": run.Error}}
}

func liveStageEvent(step domain.CollaborationStep) domain.RunEvent {
	eventType := domain.EventStageStarted
	if step.Status == domain.CollaborationStepCompleted {
		eventType = domain.EventStageCompleted
	}
	if step.Status == domain.CollaborationStepFailed {
		eventType = domain.EventStageFailed
	}
	event := step.StageEvent(eventType)
	event.SchemaVersion = domain.CurrentRunEventSchemaVersion
	event.Payload["status"] = step.Status
	return event
}

func liveDeltaEvent(runID, delta string) domain.RunEvent {
	return domain.RunEvent{Type: domain.EventModelDelta, SchemaVersion: domain.CurrentRunEventSchemaVersion, RunID: runID, Payload: map[string]any{"delta": delta}}
}

func emitCollaborationEvent(events chan<- domain.RunEvent, event domain.RunEvent) {
	if events != nil {
		events <- event
	}
}

func resumedTurnEvents(runID, mode string, events chan<- domain.RunEvent) turn.EventHandler {
	if mode != ChatModeSingle {
		return forwardReasoning(events)
	}
	return chatTurnEvents(runID, nil, events)
}

func chatTurnEvents(runID string, conversationID *string, events chan<- domain.RunEvent) turn.EventHandler {
	reasoning := forwardReasoning(events)
	return func(item turn.Event) {
		if item.Type != turn.EventModelDelta {
			reasoning(item)
			return
		}
		event := liveDeltaEvent(runID, item.Delta)
		// Resumed deltas use the original minimal wire envelope.
		if conversationID != nil {
			event.ConversationID, event.Timestamp = *conversationID, item.Timestamp
		}
		if item.Reset {
			event.Payload["reset"] = true
		}
		events <- event
	}
}

// Initiating Chat streams use the same sanitized envelope as subscribers.
// The Turn sink persists terminal/status facts and broadcasts ephemeral batches;
// this handler only forwards to the initiating response.
func forwardReasoning(events chan<- domain.RunEvent) turn.EventHandler {
	return func(item turn.Event) {
		if item.Type != turn.EventModelReasoning || item.Reasoning == nil {
			return
		}
		live, err := eventpkg.NewRunEvent(item.Reasoning.EventType(), eventpkg.EventMetadata{
			RunID: item.RunID, ConversationID: item.ConversationID, StageID: item.StepID,
			TurnID: item.TurnID, Timestamp: item.Timestamp,
		}, *item.Reasoning)
		if err == nil && events != nil {
			events <- live
		}
	}
}
