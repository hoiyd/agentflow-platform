package contextassembly

import (
	"context"
	"fmt"

	"agentflow-platform/apps/api/internal/domain"
	eventpkg "agentflow-platform/apps/api/internal/event"
	"agentflow-platform/apps/api/internal/failure"
	"agentflow-platform/apps/api/internal/inference/provider"
)

const (
	AssemblerVersion      = "context-assembler-v1"
	CompactionModeAuto    = "auto"
	CompactionModeOff     = "off"
	CompactionTriggerSoft = "soft"
	CompactionTriggerHard = "hard"
	// CompactionTriggerOverflow is a forced, single-attempt recovery after the
	// provider rejects an otherwise assembled request for context length.
	CompactionTriggerOverflow = "provider_overflow"
)

const (
	SourceSystem            = "system"
	SourcePlatformPolicy    = "platform_policy"
	SourceToolDefinition    = "tool_definition"
	SourceHistory           = "history"
	SourceCurrentInput      = "current_input"
	SourceSteering          = "steering"
	SourceMemory            = "memory"
	SourceKnowledge         = "knowledge"
	SourceCompaction        = "compaction_summary"
	SourceHistorySearch     = "session_history_retrieval"
	SourceToolCall          = "tool_call"
	SourceToolResult        = "tool_result"
	SourceTaskState         = "task_state"
	SourceSkillMetadata     = "skill_metadata"
	SourceSkillInstructions = "skill_instructions"
	SourceProjectGuidance   = "project_guidance"
)

var ErrInputBudgetExceeded = failure.New(failure.Definition{
	Message: "context input budget exceeded",
	Info: failure.Info{
		Code: "context_input_budget_exceeded", Source: "context_assembly",
		Category: failure.CategoryCapacity, Retryable: false,
	},
})

type InputBudgetError struct {
	RequiredTokens  int
	AvailableTokens int
}

func (e *InputBudgetError) Error() string {
	return fmt.Sprintf("%v: required=%d available=%d", ErrInputBudgetExceeded, e.RequiredTokens, e.AvailableTokens)
}

func (e *InputBudgetError) Unwrap() error { return ErrInputBudgetExceeded }

func (e *InputBudgetError) FailureInfo() failure.Info {
	if e == nil {
		return failure.Info{Code: "context_input_budget_exceeded", Source: "context_assembly", Category: failure.CategoryCapacity}
	}
	return failure.Info{
		Code: "context_input_budget_exceeded", Source: "context_assembly", Category: failure.CategoryCapacity,
		Details: map[string]any{"required_tokens": e.RequiredTokens, "available_tokens": e.AvailableTokens},
	}
}

// Assembly selects complete protocol messages rather than reconstructing their
// fields. Source/ReferenceID are manifest metadata, excluded from the wire JSON.
type Message = provider.Message

type Tool struct {
	Name       string
	Definition map[string]any
}

type Request struct {
	Model          string
	Messages       []Message
	Tools          []Tool
	ResponseFormat map[string]any
}

type Pack struct {
	Messages []Message
	Manifest domain.ContextManifest
}

type Session struct {
	ProjectGuidance         *domain.ProjectGuidanceSnapshot
	ValidateProjectGuidance func() error
	AgentID                 string
	Config                  domain.ContextAssemblyConfig
	Sink                    eventpkg.Sink
	History                 []domain.Message
	CurrentInput            string
	// Kept separate because internal Stage prompts are not explicit user intent.
	SkillInput    string
	Memories      []domain.RetrievedMemory
	Knowledge     []domain.RetrievedDocumentChunk
	HistorySearch []domain.RetrievedSessionHistory
	Compaction    *domain.ContextCompaction
	LoadTaskState func() (domain.TaskState, bool, error)
	// Called only when assembling a complete next request, never mid-Tool batch.
	LoadSteering func() ([]domain.RunInput, error)
	// Prior-stage read pages share the existing Knowledge budget, not Tool authority.
	LoadKnowledgeReads func() ([]domain.KnowledgeToolReadResult, error)
	Skills             []domain.SkillMetadata
	LoadSkills         func() ([]domain.SkillSnapshot, error)
	seenSteering       map[string]bool
}

type sessionKey struct{}

func WithSession(ctx context.Context, session Session) context.Context {
	session.seenSteering = make(map[string]bool)
	return context.WithValue(ctx, sessionKey{}, session)
}

// HasSteering is consulted by the same sequential Turn loop that assembles
// requests. It tracks exposure in this Turn, not model compliance.
func HasSteering(ctx context.Context, id string) bool {
	session, _ := sessionFromContext(ctx)
	return session.seenSteering[id]
}

func sessionFromContext(ctx context.Context) (Session, bool) {
	if ctx == nil {
		return Session{}, false
	}
	session, ok := ctx.Value(sessionKey{}).(Session)
	return session, ok
}

func DefaultConfig() domain.ContextAssemblyConfig {
	return domain.ContextAssemblyConfig{
		AssemblerVersion: AssemblerVersion, ContextWindowTokens: 128000, OutputReserveTokens: 8192,
		SafetyMarginTokens: 4096, HistoryMaxTokens: 64000, MemoryMaxTokens: 8000,
		KnowledgeMaxTokens: 16000, ToolResultMaxTokens: 2000, CompactionMode: CompactionModeAuto,
		HistoryRetrievalEnabled: true, HistoryRetrievalMaxResults: 8,
		HistoryRetrievalMaxChars: 12000, HistoryRetrievalMaxTokens: 3000, HistoryRetrievalWindow: 1,
		CompactionSoftThreshold: 0.70,
		CompactionHardThreshold: 0.85, CompactionRecentTokens: 16000,
		CompactionSummaryMaxTokens: 2000, CompactionTimeoutMS: 45000,
	}
}

func NormalizeConfig(config domain.ContextAssemblyConfig) domain.ContextAssemblyConfig {
	defaults := DefaultConfig()
	positiveOr := func(value, fallback int) int {
		if value > 0 {
			return value
		}
		return fallback
	}
	if config.AssemblerVersion == "" {
		config.AssemblerVersion = defaults.AssemblerVersion
	}
	config.ContextWindowTokens = positiveOr(config.ContextWindowTokens, defaults.ContextWindowTokens)
	config.OutputReserveTokens = positiveOr(config.OutputReserveTokens, defaults.OutputReserveTokens)
	config.SafetyMarginTokens = positiveOr(config.SafetyMarginTokens, defaults.SafetyMarginTokens)
	if config.OutputReserveTokens+config.SafetyMarginTokens >= config.ContextWindowTokens {
		config.OutputReserveTokens = max(1, config.ContextWindowTokens/8)
		config.SafetyMarginTokens = max(1, config.ContextWindowTokens/16)
	}
	config.HistoryMaxTokens = positiveOr(config.HistoryMaxTokens, defaults.HistoryMaxTokens)
	config.MemoryMaxTokens = positiveOr(config.MemoryMaxTokens, defaults.MemoryMaxTokens)
	config.KnowledgeMaxTokens = positiveOr(config.KnowledgeMaxTokens, defaults.KnowledgeMaxTokens)
	config.ToolResultMaxTokens = positiveOr(config.ToolResultMaxTokens, defaults.ToolResultMaxTokens)
	config.HistoryRetrievalMaxResults = positiveOr(config.HistoryRetrievalMaxResults, defaults.HistoryRetrievalMaxResults)
	config.HistoryRetrievalMaxChars = positiveOr(config.HistoryRetrievalMaxChars, defaults.HistoryRetrievalMaxChars)
	config.HistoryRetrievalMaxTokens = positiveOr(config.HistoryRetrievalMaxTokens, defaults.HistoryRetrievalMaxTokens)
	if config.HistoryRetrievalWindow < 0 {
		config.HistoryRetrievalWindow = defaults.HistoryRetrievalWindow
	}
	if config.CompactionMode != CompactionModeOff {
		config.CompactionMode = CompactionModeAuto
	}
	if config.CompactionSoftThreshold <= 0 || config.CompactionSoftThreshold >= 1 {
		config.CompactionSoftThreshold = defaults.CompactionSoftThreshold
	}
	if config.CompactionHardThreshold <= config.CompactionSoftThreshold || config.CompactionHardThreshold >= 1 {
		config.CompactionHardThreshold = defaults.CompactionHardThreshold
	}
	config.CompactionRecentTokens = positiveOr(config.CompactionRecentTokens, defaults.CompactionRecentTokens)
	if config.CompactionRecentTokens >= config.HistoryMaxTokens {
		config.CompactionRecentTokens = max(1, config.HistoryMaxTokens/4)
	}
	config.CompactionSummaryMaxTokens = positiveOr(config.CompactionSummaryMaxTokens, defaults.CompactionSummaryMaxTokens)
	if config.CompactionTimeoutMS <= 0 {
		config.CompactionTimeoutMS = defaults.CompactionTimeoutMS
	}
	return config
}
