import type { RunEvent } from "../../lib/api";
import { RetrievedContext, RetrievalMetadata, stringPayload } from "./RunRetrievalDetails";
import { BudgetEventDetail } from "./RunUsagePanel";

export function Metric({ label, value, tone = "" }: { label: string; value: string; tone?: string }) {
  return (
    <div className={`metric ${tone}`}>
      <span>{label}</span>
      <strong>{value}</strong>
    </div>
  );
}

function Detail({ label, value }: { label: string; value: string }) {
  return <div className="detail-kv"><span>{label}</span><strong>{value}</strong></div>;
}

const attemptDurations = {
  time_to_first_token_ms: "Attempt first token",
  rate_limit_wait_ms: "Local rate wait",
  owner_capacity_wait_ms: "Owner capacity wait",
  model_permit_wait_ms: "Model permit wait",
  http_duration_ms: "HTTP + stream",
  http_time_to_first_token_ms: "HTTP first token"
};

export function EventDetail({ event }: { event: RunEvent }) {
  const payload = event.payload ?? {};
  const isSkill = payload.tool_name === "skill_load" || payload.tool_name === "skill_read";
  const skillResult = isSkill && payload.result && typeof payload.result === "object" && !Array.isArray(payload.result)
    ? payload.result as Record<string, unknown> : null;
  const parameters = payload.parameters && typeof payload.parameters === "object" && !Array.isArray(payload.parameters)
    ? payload.parameters as Record<string, unknown> : null;
  const sampling = parameters && typeof parameters.temperature === "number"
    ? [
        `Temperature ${parameters.temperature}`,
        typeof parameters.top_p === "number" ? `Top-p ${parameters.top_p}` : "Top-p provider default",
        ...(typeof parameters.seed === "number" ? [`Seed ${parameters.seed}`] : [])
      ].join(" · ") : null;
  const isEstimated = payload.token_usage_estimated === true || payload.usage_estimated === true;
  const text = (key: string) => stringPayload(payload, key);
  const finish = text("finish_reason");
  const duration = eventDuration(event);
  const agent = text("agent_name") || text("agent_id");
  return (
    <div className="event-detail">
      <Detail label="Type" value={event.type} />
      <Detail label="Timestamp" value={new Date(event.timestamp).toLocaleString()} />
      {payload.simulated === true && <Detail label="Model source" value="Offline simulation" />}
      {event.type === "model.request_prepared" && sampling && <Detail label="Sampling" value={sampling} />}
      {event.type === "model.attempt_finished" && <>
        <Detail label="Attempt" value={String(payload.attempt ?? "Unknown")} />
        <Detail label="Attempt status" value={text("status") || "Unknown"} />
        {finish && <Detail label="Generation finish" value={finish === "missing" ? "Unconfirmed (not provided)" : finish} />}
        {Object.entries(attemptDurations).map(([key, label]) => {
          const value = payload[key];
          return typeof value === "number" ? <Detail key={key} label={label} value={formatDuration(value)} /> : null;
        })}
        {typeof payload.output_tokens_per_second === "number" && payload.output_tokens_per_second > 0 &&
          <Detail label="Output rate" value={`${payload.output_tokens_per_second.toFixed(1)} tok/s`} />}
        {text("error_kind") && <Detail label="Error kind" value={text("error_kind")} />}
      </>}
      {duration ? <Detail label="Duration" value={formatDuration(duration)} /> : null}
      {text("executor") && <Detail label="Executor" value={text("executor")} />}
      {text("framework") && <Detail label="Framework" value={text("framework")} />}
      {agent && <Detail label="Agent" value={agent} />}
      {"memory_enabled" in payload && <Detail label="Memory" value={payload.memory_enabled === false ? "Disabled" : "Enabled"} />}
      {"retrieval_enabled" in payload && <Detail label="Knowledge" value={payload.retrieval_enabled === false ? "Disabled" : "Enabled"} />}
      <RetrievalMetadata payload={payload} />
      {skillResult && <>
        <Detail label="Skill" value={stringPayload(skillResult, "name")} />
        <Detail label="Content hash" value={stringPayload(skillResult, "hash")} />
        {stringPayload(skillResult, "path") && <Detail label="Resource" value={stringPayload(skillResult, "path")} />}
        {typeof skillResult.next_offset === "number" && <Detail label="Resource range"
          value={`${skillResult.offset ?? 0}–${skillResult.next_offset} / ${skillResult.total_bytes ?? 0} bytes`} />}
        {skillResult.already_loaded === true && <Detail label="Activation" value="Already loaded" />}
      </>}
      {isSkill && text("error_code") && <Detail label="Skill error" value={text("error_code")} />}
      {Array.isArray(payload.configured_tools) && <Detail label="Tools"
        value={payload.configured_tools.length ? payload.configured_tools.join(", ") : "None"} />}
      {payload.usage_available !== false && ("prompt_tokens" in payload || "completion_tokens" in payload || "total_tokens" in payload) ? (
        <div className="token-strip">
          <Metric label="Prompt" value={formatTokenValue(payload.prompt_tokens, isEstimated)} />
          <Metric label="Completion" value={formatTokenValue(payload.completion_tokens, isEstimated)} />
          <Metric label="Total" value={formatTokenValue(payload.total_tokens, isEstimated)} />
        </div>
      ) : null}
      {event.type === "budget.exceeded" ? <BudgetEventDetail payload={payload} /> : null}
      <RetrievedContext payload={payload} />
      <section className="raw-json-panel">
        <div className="raw-json-title">
          <span>Raw event payload</span>
          <small>Full trace JSON</small>
        </div>
        <pre>{JSON.stringify(payload, null, 2)}</pre>
      </section>
    </div>
  );
}

export function formatTokenValue(value: unknown, estimated: boolean) {
  const numberValue = typeof value === "number" ? value : Number(value ?? 0);
  return `${Number.isFinite(numberValue) ? numberValue : 0}${estimated ? " est." : ""}`;
}

export function stepDuration(events: RunEvent[], stepId: string) {
  return events
	  .filter((event) => event.stage_id === stepId && event.type !== "model.attempt_finished")
	  .reduce((total, event) => total + eventDuration(event), 0);
}

export function eventDuration(event: RunEvent): number {
  return typeof event.payload.duration_ms === "number" ? event.payload.duration_ms : 0;
}

export function formatDuration(durationMS: number) {
  if (!durationMS) {
    return "0 ms";
  }
  if (durationMS < 1000) {
    return `${durationMS} ms`;
  }
  return `${(durationMS / 1000).toFixed(2)} s`;
}
