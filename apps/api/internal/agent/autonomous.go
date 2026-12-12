package agent

import (
	"context"
	"errors"
	"fmt"
	"log"
	"strings"
	"time"

	turnpkg "agentflow-platform/apps/api/internal/agent/turn"
	"agentflow-platform/apps/api/internal/domain"
)

var errRunCanceled = errors.New("run canceled")

type autonomousDecision struct {
	Decision    string `json:"decision"`
	Reason      string `json:"reason"`
	Question    string `json:"question"`
	FinalAnswer string `json:"final_answer"`
	ValidJSON   bool   `json:"-"`
}

type autonomousState struct {
	StartedAt   time.Time
	OutputChars int
	ToolCalls   int
	State       string
	LastAct     string
	LastReview  string
	NextIter    int
}

type humanInputNeed struct {
	Needed   bool
	Source   string
	Evidence string
	Question string
}

func (r *Runtime) PrepareAutonomousRunWithContract(ctx context.Context, agentID string, conversationID string, contract *domain.CompletionContract) (PreparedCollaborationRun, error) {
	agent, err := r.resolveAgent(agentID, conversationID)
	if err != nil {
		return PreparedCollaborationRun{}, err
	}

	prepared, err := r.prepareRun(ctx, ChatModeAutonomous, agent, nil, conversationID, contract)
	if err != nil {
		return PreparedCollaborationRun{}, err
	}
	log.Printf("autonomous_prepare run_id=%s agent_id=%s max_iterations=%d max_runtime=%s max_output_chars=%d max_tool_calls=%d", prepared.Run.ID, prepared.Agent.ID, r.autonomousLimits.MaxIterations, r.autonomousLimits.MaxRuntime, r.autonomousLimits.MaxOutputChars, r.autonomousLimits.MaxToolCalls)
	return PreparedCollaborationRun{WorkerAgent: prepared.Agent, Run: prepared.Run}, nil
}

func (r *Runtime) RunAutonomous(ctx context.Context, prepared PreparedCollaborationRun, task string) (<-chan domain.RunEvent, <-chan error) {
	initial := autonomousState{StartedAt: time.Now().UTC()}
	return streamRunEvents(func(events chan<- domain.RunEvent) error {
		return r.runAutonomousFromState(ctx, prepared, task, initial, events)
	})
}

func (r *Runtime) ResumeRecoverableAutonomous(ctx context.Context, runID string, recoveryNote string) (<-chan domain.RunEvent, <-chan error) {
	return streamRunEvents(func(events chan<- domain.RunEvent) error {
		run, ok, err := r.store.GetRun(strings.TrimSpace(runID))
		if err != nil {
			return rejectRecovery(err)
		}
		if !ok {
			return rejectRecovery(fmt.Errorf("run not found"))
		}
		if run.Status != domain.RunFailedRecoverable {
			return rejectRecovery(fmt.Errorf("run is not recoverable"))
		}

		steps, err := r.store.ListCollaborationSteps(run.ID)
		if err != nil {
			return rejectRecovery(err)
		}
		restored, err := r.restoreRuntime(run)
		if err != nil {
			return rejectRecovery(err)
		}
		if restored.mode != ChatModeAutonomous {
			return rejectRecovery(fmt.Errorf("run %s uses %q mode, not %q", run.ID, restored.mode, ChatModeAutonomous))
		}
		if strings.TrimSpace(recoveryNote) != "" {
			if err := r.resetProgressGuard(run); err != nil {
				return rejectRecovery(err)
			}
		}
		if err := r.checkpoints.ValidateResume(ctx, run); err != nil {
			return rejectRecovery(fmt.Errorf("restore durable checkpoints: %w", err))
		}

		run, err = r.restoreRecoverableRun(ctx, run)
		if err != nil {
			return err
		}
		recoveryStep, err := r.store.CreateCollaborationStep(domain.CollaborationStep{
			RunID:          run.ID,
			ConversationID: run.ConversationID,
			Role:           "recovery",
			AgentID:        run.AgentID,
			Status:         domain.CollaborationStepCompleted,
			Iteration:      nextAutonomousIteration(steps),
			Input:          "Resume failed recoverable autonomous run.",
			Output:         strings.TrimSpace(recoveryNote),
		})
		if err != nil {
			return err
		}
		log.Printf("autonomous_recovery_resume run_id=%s recovery_step_id=%s note_len=%d", run.ID, recoveryStep.ID, len(recoveryNote))
		if err := r.publishStage(ctx, recoveryStep, domain.EventStageCompleted); err != nil {
			return err
		}
		events <- liveRunEvent(run)
		events <- liveStageEvent(recoveryStep)

		state := rebuildRecoverableAutonomousState(steps, recoveryStep)
		prepared := PreparedCollaborationRun{WorkerAgent: restored.agent, Run: run}
		return r.runAutonomousFromState(ctx, prepared, firstAutonomousTask(steps), state, events)
	})
}

func (r *Runtime) runAutonomousFromState(ctx context.Context, prepared PreparedCollaborationRun, task string, initial autonomousState, events chan<- domain.RunEvent) error {
	executionCtx, releaseCancellation := r.bindRunCancellation(ctx, prepared.Run.ID)
	defer releaseCancellation()

	limits, err := r.limitsForRun(prepared.Run.ID)
	if err != nil {
		return err
	}
	startedAt := initial.StartedAt
	if startedAt.IsZero() {
		startedAt = time.Now().UTC()
	}
	outputChars := initial.OutputChars
	toolCalls := initial.ToolCalls
	state := initial.State
	if strings.TrimSpace(state) == "" {
		state = "No prior autonomous work."
	}
	lastAct := initial.LastAct
	lastReview := initial.LastReview
	nextIter := max(1, initial.NextIter)
	if nextIter > limits.MaxIterations {
		reason := "recovered after max_iterations reached"
		r.emitAutonomousProgress(events, prepared.Run.ID, limits, startedAt, limits.MaxIterations, outputChars, toolCalls, reason)
		return r.finishAutonomous(executionCtx, events, prepared, limits.MaxIterations, task, lastAct, lastReview, reason)
	}

	for iteration := nextIter; iteration <= limits.MaxIterations; iteration++ {
		if err := r.heartbeatRun(prepared.Run.ID); err != nil {
			return err
		}
		r.emitAutonomousProgress(events, prepared.Run.ID, limits, startedAt, iteration, outputChars, toolCalls, "")
		if err := r.stopIfCanceled(events, prepared.Run.ID); err != nil {
			return iterationError(err)
		}
		if reason := limitStopReason(limits, outputChars); reason != "" {
			r.emitAutonomousProgress(events, prepared.Run.ID, limits, startedAt, iteration, outputChars, toolCalls, reason)
			return r.finishAutonomous(executionCtx, events, prepared, iteration, task, lastAct, lastReview, reason)
		}

		log.Printf("autonomous_iteration_start run_id=%s iteration=%d output_chars=%d tool_calls=%d", prepared.Run.ID, iteration, outputChars, toolCalls)

		runStage := func(role, prompt, input string) (string, error) {
			output, err := r.runAutonomousStep(executionCtx, events, prepared, iteration, role, prompt, input, userInputRetrievalQuery(task))
			if err != nil {
				return "", err
			}
			outputChars += len(output)
			r.emitAutonomousProgress(events, prepared.Run.ID, limits, startedAt, iteration, outputChars, toolCalls, "")
			if role != "decide" {
				err = r.stopIfCanceled(events, prepared.Run.ID)
			}
			return output, err
		}
		observe, err := runStage("observe", autonomousObservePrompt(), autonomousObserveInput(task, state, limits, startedAt, outputChars, toolCalls))
		if err != nil {
			return iterationError(err)
		}
		plan, err := runStage("plan", autonomousPlanPrompt(), autonomousPlanInput(task, observe, state))
		if err != nil {
			return iterationError(err)
		}
		act, err := runStage("act", autonomousActPrompt(prepared.WorkerAgent), autonomousActInput(task, plan, state))
		if err != nil {
			return iterationError(err)
		}
		lastAct = act
		review, err := runStage("review", autonomousReviewPrompt(), autonomousReviewInput(task, plan, act))
		if err != nil {
			return iterationError(err)
		}
		lastReview = review
		decide, err := runStage("decide", autonomousDecidePrompt(), autonomousDecideInput(task, observe, plan, act, review, iteration, limits))
		if err != nil {
			return iterationError(err)
		}

		decision := parseAutonomousDecision(decide)
		if !decision.ValidJSON || decision.Decision == "" {
			decision.Decision = "continue"
			decision.Reason = "decide step did not return usable JSON; continuing within safety limits"
			if iteration == limits.MaxIterations {
				decision.Decision = "stop"
				decision.Reason = "decide step did not return usable JSON at max iteration"
			}
			log.Printf("autonomous_decision_fallback run_id=%s iteration=%d reason=%q", prepared.Run.ID, iteration, decision.Reason)
		}
		limitReason := limitStopReason(limits, outputChars)
		if limitReason != "" {
			decision.Decision = "stop"
			decision.Reason = limitReason
		}
		if limitReason == "" && decision.Decision != "ask_user" {
			if need := inferHumanInputNeed(observe, plan, act, review, decide); need.Needed {
				decision.Decision = "ask_user"
				decision.Reason = fmt.Sprintf("human input guard detected missing user information in %s: %s", need.Source, need.Evidence)
				decision.Question = need.Question
				log.Printf("autonomous_hitl_guard run_id=%s iteration=%d source=%s evidence=%q question=%q", prepared.Run.ID, iteration, need.Source, need.Evidence, need.Question)
			}
		}
		if decision.Decision == "stop" || iteration == limits.MaxIterations {
			r.emitAutonomousProgress(events, prepared.Run.ID, limits, startedAt, iteration, outputChars, toolCalls, decision.Reason)
		}
		log.Printf("autonomous_iteration_decision run_id=%s iteration=%d decision=%s reason=%q output_chars=%d", prepared.Run.ID, iteration, decision.Decision, decision.Reason, outputChars)

		if decision.Decision == "ask_user" {
			if r.clarifications == nil {
				return errors.New("autonomous human input requires a clarification store")
			}
			question := strings.TrimSpace(decision.Question)
			if question == "" {
				question = "Please provide the missing information needed to continue."
			}
			step, err := r.store.CreateCollaborationStep(domain.CollaborationStep{
				RunID:          prepared.Run.ID,
				ConversationID: prepared.Run.ConversationID,
				Role:           "human_input",
				AgentID:        prepared.WorkerAgent.ID,
				Status:         domain.CollaborationStepRunning,
				Iteration:      iteration,
				Input:          strings.TrimSpace(decision.Reason),
				Output:         question,
			})
			if err != nil {
				return err
			}
			log.Printf("autonomous_waiting_for_user run_id=%s iteration=%d question=%q reason=%q", prepared.Run.ID, iteration, question, decision.Reason)
			if err := r.publishStage(executionCtx, step, domain.EventStageStarted); err != nil {
				return err
			}
			run, err := r.suspendHumanInputClarification(executionCtx, prepared, step, question, task)
			if err != nil {
				return err
			}
			events <- liveStageEvent(step)
			events <- liveRunEvent(run)
			return nil
		}

		if decision.Decision == "stop" || iteration == limits.MaxIterations {
			reason := strings.TrimSpace(decision.Reason)
			if reason == "" && iteration == limits.MaxIterations {
				reason = "max_iterations reached"
			}
			finalAnswer := strings.TrimSpace(decision.FinalAnswer)
			if finalAnswer == "" {
				finalAnswer = formatAutonomousFallbackFinal(task, lastAct, lastReview, reason)
			}
			return r.emitAutonomousFinal(executionCtx, events, prepared, iteration, reason, finalAnswer)
		}

		state = fmt.Sprintf("Previous observation:\n%s\n\nPrevious plan:\n%s\n\nPrevious action result:\n%s\n\nPrevious review:\n%s\n\nDecision: %s", observe, plan, act, review, decision.Reason)
	}
	return nil
}

// Suppress only an acknowledged cancellation, never a joined checkpoint failure.
func iterationError(err error) error {
	if err == errRunCanceled {
		return nil
	}
	return err
}

func (r *Runtime) runAutonomousStep(ctx context.Context, events chan<- domain.RunEvent, prepared PreparedCollaborationRun, iteration int, role string, systemPrompt string, input string, query retrievalQuery) (string, error) {
	if resumed, ok := ctx.Value(resumedIterationKey{}).(int); ok && resumed == iteration {
		steps, err := r.store.ListCollaborationSteps(prepared.Run.ID)
		if err != nil {
			return "", err
		}
		for i := len(steps) - 1; i >= 0; i-- {
			s := steps[i]
			if s.Iteration == iteration && s.Role == role && s.Status == domain.CollaborationStepCompleted {
				return s.Output, nil
			}
		}
	}
	if err := r.heartbeatRun(prepared.Run.ID); err != nil {
		return "", err
	}
	if err := r.stopIfCanceled(events, prepared.Run.ID); err != nil {
		return "", err
	}
	step, err := r.startStage(ctx, events, prepared.Run, domain.CollaborationStep{
		Role: role, AgentID: prepared.WorkerAgent.ID, Iteration: iteration, Input: input,
	})
	if err != nil {
		return "", err
	}

	if err := r.stopAutonomousStageIfCanceled(ctx, events, step); err != nil {
		return "", err
	}
	query.StageID = step.ID
	retrievedMemories, retrievedChunks := r.retrieveContext(ctx, prepared.Run.ID, query, prepared.WorkerAgent.MemoryEnabled, prepared.WorkerAgent.RetrievalEnabled, map[string]any{
		"executor":   domain.DefaultAgentExecutor,
		"framework":  "agentflow-native",
		"stage_role": role,
	})
	request := turnpkg.Request{
		RunID: prepared.Run.ID, StepID: step.ID, ConversationID: prepared.Run.ConversationID,
		Agent: prepared.WorkerAgent, Role: role, SystemPrompt: systemPrompt, Input: input,
		SkillInput: query.Text,
		ModelMode:  turnpkg.ModelModeText,
		Context:    turnpkg.Context{Memories: retrievedMemories, Chunks: retrievedChunks},
		Metadata:   map[string]any{"iteration": iteration},
		Sink:       r.runEventSink(),
	}
	if role == "act" {
		// Only Act has Tool authority. Restore the Run's frozen allowlist rather
		// than consulting live enabled flags between iterations or on Resume.
		restored, err := r.restoreRuntime(prepared.Run)
		if err != nil {
			return "", r.failCollaborationStage(ctx, events, step, err)
		}
		request.Agent = restored.agent
		if restored.modelConfigured {
			request.Catalog = restored.catalog
			request.ModelMode = turnpkg.ModelModeAgentStream
		}
	}
	result, err := r.turnEngine.Execute(ctx, request, forwardReasoning(events))
	if err != nil {
		if turnpkg.IsWaiting(err) {
			return "", err
		}
		if ctx.Err() != nil {
			if stopErr := r.stopAutonomousStageIfCanceled(ctx, events, step); stopErr != nil {
				return "", stopErr
			}
		}
		return "", r.failCollaborationStage(ctx, events, step, err)
	}
	if err := r.stopAutonomousStageIfCanceled(ctx, events, step); err != nil {
		return "", err
	}
	output := result.Output
	_, err = r.completeStage(ctx, step.ID, output, events)
	if err != nil {
		return "", err
	}
	if err := r.heartbeatRun(prepared.Run.ID); err != nil {
		return "", err
	}
	return output, nil
}
