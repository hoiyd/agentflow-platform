import { APIError, apiRequest, stringValue, numberValue, type APIRequestPolicy } from "./api-client.ts";
import type { ChatEvent, ContractSchemas, PartialOutput, RunEvent, RunProjectionSnapshot } from "./api-types.ts";

type RunObservationOptions = {
  afterSequence?: number;
  signal?: AbortSignal;
  onEvent: (event: ChatEvent, sequence: number, replayed: boolean) => void;
  onSnapshot: (snapshot: RunProjectionSnapshot) => void;
  onOutput?: (output: PartialOutput) => void;
};

export async function requestChatEventStream(
  path: string, init: RequestInit, policy: Omit<APIRequestPolicy, "requireBody">, onEvent: (event: ChatEvent) => void
) {
  const response = await apiRequest(path, init, { ...policy, requireBody: true });
  await readChatEventStream(response, onEvent);
}

export async function readChatEventStream(response: Response, onEvent: (event: ChatEvent) => void) {
  await readSSE(response, ({ data }) => {
    const decoded = JSON.parse(data) as ChatEvent | RunEvent;
    const projected = projectRunEvent(decoded);
    assertStreamAccess(projected);
    onEvent(projected);
  });
}

export async function observeRunEvents(runId: string, options: RunObservationOptions): Promise<void> {
  let cursor = Math.max(0, options.afterSequence ?? 0);
  for (let attempt = 0; attempt < 4 && !options.signal?.aborted; attempt += 1) {
    let snapshotReceived = false;
    let stopped = false;
    let streamError = "";
    try {
      const response = await apiRequest(
        `/api/runs/${runId}/events?after=${cursor}`,
        { cache: "no-store", signal: options.signal },
        { errorMessage: "Failed to observe run", includeErrorBody: true, requireBody: true }
      );
      await readSSE(response, ({ event, id, data }) => {
        if (event === "run.snapshot") {
          if (id > cursor) cursor = id;
          const snapshot = JSON.parse(data) as RunProjectionSnapshot;
          options.onSnapshot(snapshot);
          snapshotReceived = true;
          stopped = runObservationStopped(snapshot.run.status);
          return;
        }
        if (id > 0 && id <= cursor) return;
        if (id > cursor) cursor = id;
        const decoded = JSON.parse(data) as ChatEvent | RunEvent;
        if ("schema_version" in decoded && decoded.type === "model.output_checkpoint") {
          options.onOutput?.({ ...decoded.payload, run_id: decoded.run_id, turn_id: decoded.turn_id,
            stage_id: decoded.stage_id, sequence: id } as PartialOutput);
          return;
        }
        const projected = projectRunEvent(decoded);
        assertStreamAccess(projected);
        if (projected.type === "error") {
          streamError = formatChatError(projected);
          return;
        }
        options.onEvent(projected, id, !snapshotReceived);
        if (projected.type === "run_state") stopped = runObservationStopped(projected.status);
      });
      if (stopped) return;
      throw new Error(streamError || "Run event stream closed before the run stopped");
    } catch (error) {
      if (options.signal?.aborted) return;
      if (error instanceof APIError && !error.retryable) throw error;
      if (attempt === 3) throw error;
    }
    await new Promise((resolve) => setTimeout(resolve, 250 * 2 ** attempt));
  }
}

export function formatChatError(event: Extract<ChatEvent, { type: "error" }>): string {
  // The server deliberately hides 5xx bodies; keep its safe diagnostic identity.
  const identity = event.code ? ` [${event.source ? `${event.source}:` : ""}${event.code}]` : "";
  const request = event.request_id ? ` (request ${event.request_id})` : "";
  return `${event.error}${identity}${request}`;
}

function assertStreamAccess(event: ChatEvent) {
  if (event.type !== "error" || event.source !== "http_api") return;
  const status = event.code === "unauthenticated" ? 401 : event.code === "forbidden" ? 403 : event.code === "not_found" ? 404 : 0;
  if (!status) return;
  if (status === 401 && typeof window !== "undefined") {
    window.dispatchEvent(new Event("agentflow-auth-required"));
  }
  // SSE has already returned HTTP 200. Preserve the later authorization failure
  // as a non-retryable API error instead of retrying a revoked observer.
  throw new APIError(formatChatError(event), { status, code: event.code, source: event.source,
    category: event.category, retryable: false, requestId: event.request_id });
}

type SSEFrame = { event: string; id: number; data: string };

async function readSSE(response: Response, onFrame: (frame: SSEFrame) => void) {
  if (!response.body) {
    return;
  }
  const reader = response.body.getReader();
  const decoder = new TextDecoder();
  let buffer = "";

  try {
    while (true) {
      const { value, done } = await reader.read();
      if (done) {
        break;
      }
      buffer = (buffer + decoder.decode(value, { stream: true })).replaceAll("\r\n", "\n");
      const events = buffer.split("\n\n");
      buffer = events.pop() ?? "";

      for (const rawEvent of events) {
        const lines = rawEvent.split("\n");
        const dataLine = lines.find((line) => line.startsWith("data: "));
        if (!dataLine) {
          continue;
        }
        const event = lines.find((line) => line.startsWith("event: "))?.slice(7) ?? "message";
        const rawID = lines.find((line) => line.startsWith("id: "))?.slice(4) ?? "";
        const id = /^\d+$/.test(rawID) ? Number(rawID) : 0;
        onFrame({ event, id, data: dataLine.slice(6) });
      }
    }
  } finally {
    await reader.cancel().catch(() => {});
    reader.releaseLock();
  }
}

function runObservationStopped(status: string) {
  return status === "waiting_for_user" || status === "completed" || status === "failed" ||
    status === "failed_recoverable" || status === "canceled";
}

function projectRunEvent(event: ChatEvent | RunEvent): ChatEvent {
  if (!("schema_version" in event)) return event;
  const payload = event.payload ?? {};
  if ((event.type === "tool.progress" || event.type === "tool.completed" || event.type === "tool.failed") &&
    typeof payload.tool_call_id === "string" && event.turn_id) {
    return { type: "tool_progress", run_id: event.run_id, turn_id: event.turn_id, stage_id: event.stage_id,
      tool_call_id: payload.tool_call_id, tool_name: String(payload.tool_name ?? "Tool"), sequence: event.sequence ?? 0,
      status: event.type === "tool.progress" ? "running" : event.type === "tool.completed" ? "completed" :
        payload.error_code === "execution_canceled" || payload.error_code === "execution_timeout" || payload.synthetic === true ? "interrupted" : "failed",
      update: event.type === "tool.progress" ? {
        phase: String(payload.phase ?? ""), message: stringValue(payload.message),
        completed: numberValue(payload.completed), total: numberValue(payload.total), truncated: payload.truncated === true
      } : undefined };
  }
  // Planner streaming is execution evidence, not the final conversation answer.
  if (event.type === "model.delta" && payload.role === "planner") return { type: "model_delta", delta: "" };
  if (event.type === "model.delta") return { type: "model_delta", delta: String(payload.delta ?? ""), reset: payload.reset === true };
  if (event.type === "model.reasoning" || event.type === "model.reasoning_delta") {
    // Only the dedicated live event may carry a sanitized receiving prefix.
    const live = event.type === "model.reasoning_delta";
    if (event.run_id && event.turn_id && typeof payload.model_call_id === "string" && payload.model_call_id &&
      payload.format === "deepseek_reasoning_content" &&
      (payload.status === "receiving" || payload.status === "complete" || payload.status === "interrupted") &&
      (payload.text === undefined || (typeof payload.text === "string" && new TextEncoder().encode(payload.text).length <= 16384)) &&
      (live ? payload.status === "receiving" && !!payload.text : payload.status === "complete" || !payload.text) &&
      (payload.truncated === undefined || typeof payload.truncated === "boolean")) {
      return { type: "model_reasoning", run_id: event.run_id, turn_id: event.turn_id,
        stage_id: event.stage_id, model_call_id: payload.model_call_id, format: payload.format,
        status: payload.status, text: payload.text as string | undefined, truncated: payload.truncated as boolean | undefined };
    }
    return { type: "model_delta", delta: "" };
  }
  if (event.type === "run.progress") return {
    type: "run_progress", conversation_id: event.conversation_id ?? "", run_id: event.run_id,
    agent_id: stringValue(payload.agent_id), iteration: numberValue(payload.iteration), max_iterations: numberValue(payload.max_iterations),
    elapsed_seconds: numberValue(payload.elapsed_seconds), max_runtime_seconds: numberValue(payload.max_runtime_seconds),
    output_chars: numberValue(payload.output_chars), max_output_chars: numberValue(payload.max_output_chars),
    tool_calls: numberValue(payload.tool_calls), max_tool_calls: numberValue(payload.max_tool_calls), stop_reason: stringValue(payload.stop_reason)
  };
  if (event.type.startsWith("stage.")) return {
    type: "stage_state", conversation_id: event.conversation_id ?? "", run_id: event.run_id,
    agent_id: stringValue(payload.agent_id), role: stringValue(payload.name) ?? "stage",
    status: stringValue(payload.status) ?? event.type.slice("stage.".length), iteration: numberValue(payload.iteration),
    input: stringValue(payload.input), output: stringValue(payload.output), error: stringValue(payload.error)
  };
  if (event.type === "run.plan_recorded") return { type: "model_delta", delta: "" };
  if (event.type.startsWith("run.")) return {
    type: "run_state", conversation_id: event.conversation_id ?? "", run_id: event.run_id,
    agent_id: stringValue(payload.agent_id) ?? "", status: runStatusValue(payload.status) ?? fallbackRunStatus(event.type)
  };
  return { type: "model_delta", delta: "" };
}

export function runStatusValue(value: unknown): ContractSchemas["RunStatus"] | undefined {
  if (typeof value !== "string") return undefined;
  const statuses: ContractSchemas["RunStatus"][] = [
    "queued", "running", "waiting_for_user", "completed", "failed", "failed_recoverable", "canceling", "canceled"
  ];
  return statuses.find((status) => status === value);
}
function fallbackRunStatus(eventType: string): ContractSchemas["RunStatus"] {
  if (eventType === "run.created") return "queued";
  if (eventType === "run.waiting_for_user") return "waiting_for_user";
  if (eventType === "run.completed") return "completed";
  if (eventType === "run.failed") return "failed";
  if (eventType === "run.cancel_requested") return "canceling";
  if (eventType === "run.canceled") return "canceled";
  return "running";
}
