package agent

import (
	"fmt"
	"strings"
	"time"

	"agentflow-platform/apps/api/internal/domain"
)

func firstAutonomousTask(steps []domain.CollaborationStep) string {
	for _, step := range steps {
		if step.Role == "observe" && strings.TrimSpace(step.Input) != "" {
			if before, _, ok := strings.Cut(step.Input, "\n\nCurrent state:"); ok {
				return strings.TrimSpace(strings.TrimPrefix(before, "User task:"))
			}
			return strings.TrimSpace(step.Input)
		}
	}
	return "Continue the autonomous task."
}

func rebuildAutonomousState(previousSteps []domain.CollaborationStep, completedHumanInput domain.CollaborationStep) autonomousState {
	return rebuildAutonomousHistory(previousSteps, completedHumanInput, true)
}

func rebuildRecoverableAutonomousState(previousSteps []domain.CollaborationStep, recoveryStep domain.CollaborationStep) autonomousState {
	return rebuildAutonomousHistory(previousSteps, recoveryStep, false)
}

func rebuildAutonomousHistory(previousSteps []domain.CollaborationStep, boundary domain.CollaborationStep, humanInput bool) autonomousState {
	maxIteration := 0
	state := autonomousState{OutputChars: len(boundary.Output)}
	parts := []string{"Recoverable run resumed from saved steps."}
	prefix := "Previous "
	if text := strings.TrimSpace(boundary.Output); humanInput {
		parts[0] = "Human input received:\n" + text
		maxIteration, prefix = boundary.Iteration, ""
	} else if text != "" {
		parts = append(parts, "Recovery note:\n"+text)
	}
	for _, step := range previousSteps {
		// Crash recovery rebuilds from committed work; human input continues
		// an active iteration and retains everything it already spent.
		if !humanInput && (step.Status != domain.CollaborationStepCompleted || step.Role == "recovery") {
			continue
		}
		state.OutputChars += len(step.Output)
		maxIteration = max(maxIteration, step.Iteration)
		if strings.TrimSpace(step.Output) == "" {
			continue
		}
		switch step.Role {
		case "act":
			state.LastAct = step.Output
		case "review":
			state.LastReview = step.Output
		}
		if !humanInput || step.Iteration == boundary.Iteration {
			parts = append(parts, fmt.Sprintf("%s%s output:\n%s", prefix, step.Role, step.Output))
		}
	}
	state.StartedAt, state.State, state.NextIter = time.Now().UTC(), strings.Join(parts, "\n\n"), maxIteration+1
	return state
}

func nextAutonomousIteration(steps []domain.CollaborationStep) int {
	next := 1
	for _, step := range steps {
		if step.Iteration >= next {
			next = step.Iteration + 1
		}
	}
	return next
}
