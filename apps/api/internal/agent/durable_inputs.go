package agent

import (
	"context"

	"agentflow-platform/apps/api/internal/domain"
)

// RuntimeInbox persists input application at the shared execution boundary.
// It does not select models, mutate policy, or execute queued Runs itself.
type RuntimeInbox interface {
	ConsumeSteering(context.Context, string, string, string) ([]domain.RunInput, error)
	CreateInputRun(context.Context, string, string, bool, string, string, domain.RuntimeSnapshot, *domain.CompletionContract) (domain.Run, error)
}

type followupKey struct{}
type followupInput struct {
	id, owner    string
	allowStopped bool
}

// WithFollowupInput is used only by the application dispatcher after admission.
// Its owner must come from the authenticated request, never a submitted JSON field.
func WithFollowupInput(ctx context.Context, id, owner string, allowStopped bool) context.Context {
	return context.WithValue(ctx, followupKey{}, followupInput{id, owner, allowStopped})
}

func (r *Runtime) prepareRun(ctx context.Context, mode string, agent domain.Agent, candidates []domain.Agent, conversationID string, contract *domain.CompletionContract) (PreparedRun, error) {
	snapshot, err := r.captureRuntimeSnapshot(mode, agent, candidates)
	if err != nil {
		return PreparedRun{}, err
	}
	if err := r.freezeProjectGuidance(ctx, conversationID, &snapshot); err != nil {
		return PreparedRun{}, err
	}
	if err := freezeKnowledgeScope(ctx, &snapshot); err != nil {
		return PreparedRun{}, err
	}
	if err := freezeExecutionIntent(ctx, &snapshot); err != nil {
		return PreparedRun{}, err
	}
	var run domain.Run
	if input, ok := ctx.Value(followupKey{}).(followupInput); ok && r.inbox != nil {
		run, err = r.inbox.CreateInputRun(ctx, input.id, input.owner, input.allowStopped, snapshot.Agent.ID, conversationID, snapshot, contract)
	} else {
		run, err = r.store.CreateRunWithContract(snapshot.Agent.ID, conversationID, snapshot, contract)
	}
	if err != nil {
		return PreparedRun{}, err
	}
	agent = restoreAgent(run.RuntimeSnapshot.Agent)
	run, err = r.startRun(run)
	if err != nil {
		return PreparedRun{}, err
	}
	return PreparedRun{Agent: agent, Run: run}, nil
}
