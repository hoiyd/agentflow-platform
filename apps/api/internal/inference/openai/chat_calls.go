package openai

import (
	"context"

	"agentflow-platform/apps/api/internal/budget"
	"agentflow-platform/apps/api/internal/inference/provider"
	"agentflow-platform/apps/api/internal/redaction"
)

func (c *Client) PrepareAgentChat(ctx context.Context, request provider.ChatRequest) (provider.PreparedChat, error) {
	if !c.HasAPIKey() {
		return provider.PreparedChat{}, missingCredentialError("chat.prepare")
	}
	raw := ensureCurrentInput(buildMessagesWithSystemPrompt(request.SystemPrompt, request.History, request.ToolNames), request.Latest)
	prepared, err := c.prepareModelContextForModel(ctx, c.model, raw, request.Definitions)
	if err != nil {
		return provider.PreparedChat{}, err
	}
	return provider.PreparedChat{RawMessages: raw, Messages: prepared.messages, Manifest: prepared.manifest, Latest: request.Latest, SystemPrompt: request.SystemPrompt}, nil
}

func (c *Client) PrepareFollowup(ctx context.Context, raw []provider.Message, definitions []map[string]any) (provider.PreparedChat, error) {
	if !c.HasAPIKey() {
		return provider.PreparedChat{}, missingCredentialError("chat.prepare_followup")
	}
	prepared, err := c.prepareModelContext(ctx, raw, definitions)
	if err != nil {
		return provider.PreparedChat{}, err
	}
	return provider.PreparedChat{RawMessages: raw, Messages: prepared.messages, Manifest: prepared.manifest}, nil
}

func (c *Client) StreamToolRound(ctx context.Context, prepared provider.PreparedChat, definitions []map[string]any, trace provider.ChatTrace, events chan<- provider.StreamEvent) (provider.ChatChoice, error) {
	if !c.HasAPIKey() {
		return provider.ChatChoice{}, missingCredentialError("chat.tool_selection")
	}
	result, err := c.streamPrepared(ctx, prepared, trace, events, "tool_selection", definitions, true)
	if err != nil {
		return provider.ChatChoice{}, err
	}
	return result.choice, nil
}

func toolNames(definitions []map[string]any) []string {
	names := make([]string, 0, len(definitions))
	for _, definition := range definitions {
		names = append(names, toolDefinitionName(definition))
	}
	return names
}

func (c *Client) StreamAnswer(ctx context.Context, prepared provider.PreparedChat, kind provider.ChatStreamKind, trace provider.ChatTrace, events chan<- provider.StreamEvent) (bool, error) {
	if !c.HasAPIKey() {
		return false, missingCredentialError("chat.stream")
	}
	result, err := c.streamPrepared(ctx, prepared, trace, events, kind, nil, false)
	return result.answerEmitted, err
}

func (c *Client) streamPrepared(ctx context.Context, prepared provider.PreparedChat, trace provider.ChatTrace, events chan<- provider.StreamEvent, kind provider.ChatStreamKind, definitions []map[string]any, toolRound bool) (streamAttemptResult, error) {
	start := map[string]any{
		"model": c.model, "call_kind": string(kind), "messages": messagesForTrace(prepared.Messages),
		"input_chars": messagesTextLength(prepared.Messages),
	}
	if toolRound {
		start["enabled_tools"] = toolNames(definitions)
	}
	if toolRound || kind == provider.ChatStreamAnswer {
		if len(trace.Memories) > 0 {
			start["retrieved_memories"] = retrievedMemoryPayload(trace.Memories)
		}
		if len(trace.Knowledge) > 0 {
			start["retrieved_chunks"] = retrievedChunkPayload(trace.Knowledge)
		}
	}
	manifest := prepared.Manifest
	span := trace.Recorder.LLMStart(ctx, trace.RunID, trace.StepID, mergePayload(start, contextTracePayload(manifest)))
	streamCtx := budget.WithOperation(ctx, manifest.ModelCallID)
	streamCtx = withOutputTokenLimit(streamCtx, manifest.OutputReserveTokens)
	result, err := c.streamChat(withRequestManifest(streamCtx, manifest), prepared.Messages, definitions, events)
	if err != nil {
		if toolRound && isToolCallingUnsupported(err) {
			err = toolCallingUnsupportedError(err)
		}
		payload := addModelErrorMetadata(map[string]any{
			"source": "llm", "stage": string(kind), "model": c.model, "error": err.Error(),
		}, err)
		if toolRound && result.output != "" {
			if modelErr, ok := AsModelError(err); ok && modelErr.Kind == ErrorIncompleteOutput {
				redacted, _ := redaction.Text(result.output)
				payload["partial_output_preview"] = truncateText(redacted, 600)
				payload["partial_output_chars"] = len(result.output)
			}
		}
		trace.Recorder.Error(ctx, trace.RunID, trace.StepID, payload)
		return result, err
	}
	if !toolRound && !result.answerEmitted {
		return result, invalidResponseError("chat.stream", "model stream returned no content", nil)
	}
	end := map[string]any{"model": c.model, "output": result.output, "output_chars": len(result.output)}
	if toolRound && len(result.choice.ToolCalls) > 0 {
		end["tool_call_count"] = len(result.choice.ToolCalls)
		end["manifest_id"] = manifest.ID
	}
	trace.Recorder.LLMEnd(ctx, span, tokenPayload(end, result.usage))
	return result, nil
}
