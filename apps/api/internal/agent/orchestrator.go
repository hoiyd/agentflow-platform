package agent

import (
	"context"
	"fmt"
	"strings"

	"agentflow-platform/apps/api/internal/domain"
)

const (
	ChatModeSingle     = "single"
	ChatModeAutonomous = "autonomous"
)

type AutonomousProgress struct {
	Iteration         int
	MaxIterations     int
	ElapsedSeconds    int
	MaxRuntimeSeconds int
	OutputChars       int
	MaxOutputChars    int
	ToolCalls         int
	MaxToolCalls      int
	StopReason        string
}

func NormalizeChatMode(mode string) string {
	if strings.TrimSpace(mode) == ChatModeAutonomous {
		return ChatModeAutonomous
	}
	return ChatModeSingle
}

func extractJSONObject(value string) (string, error) {
	value = strings.TrimSpace(value)
	start := strings.Index(value, "{")
	end := strings.LastIndex(value, "}")
	if start < 0 || end < start {
		return "", fmt.Errorf("decision response did not contain a json object")
	}
	return value[start : end+1], nil
}

func (r *Runtime) emitCompletedAnswer(ctx context.Context, runID string, text string, events chan<- domain.RunEvent) {
	text = strings.TrimSpace(text)
	if text == "" || ctx.Err() != nil {
		return
	}
	item := liveDeltaEvent(runID, text)
	select {
	case <-ctx.Done():
		return
	case events <- item:
		r.publishLive(item)
	}
}
