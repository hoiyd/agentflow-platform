import { useState } from "react";
import { Pencil } from "lucide-react";
import { useWorkspaceReadOnly } from "../identity/WorkspaceContext";
import { MemoryMutationDialog } from "../memory/MemoryMutationDialog";
import type { RunEvent } from "../../lib/api";
import type {
  ContextSelectionInfo,
  FusionInfo,
  RetrievedDocumentChunk,
  KnowledgeSecurityInfo,
  RelevanceGateInfo,
  RerankerInfo
} from "../../lib/knowledge-api";

type RetrievedMemoryPayload = {
  id?: string;
  kind?: string;
  content?: string;
  similarity?: number;
  score?: number;
};

// Replay flattens ranking and chunk fields; older events may omit either.
type RetrievedChunkPayload = Partial<RetrievedDocumentChunk & RetrievedDocumentChunk["chunk"]> & {
  chunk_id?: string;
  document_title?: string;
};

function retrievalLabels(payload: Record<string, unknown>, missing: string) {
  function label<T>(value: unknown, format: (input: T) => string) {
    return value && typeof value === "object" && !Array.isArray(value) ? format(value as T) : missing;
  }
  return {
    fusionLabel: label(payload.fusion, fusionLabel),
    rerankerLabel: label(payload.reranker, rerankerLabel),
    relevanceGateLabel: label(payload.relevance_gate, relevanceGateLabel),
    knowledgeSecurityLabel: label(payload.knowledge_security, knowledgeSecurityLabel),
    contextSelectionLabel: label(payload.context_selection, contextSelectionLabel)
  };
}

function retrievalFields(labels: ReturnType<typeof retrievalLabels>) {
  return {
    Fusion: labels.fusionLabel,
    Reranker: labels.rerankerLabel,
    "Relevance Gate": labels.relevanceGateLabel,
    "Knowledge security": labels.knowledgeSecurityLabel,
    "Context selection": labels.contextSelectionLabel
  };
}

export function RetrievalMetadata({ payload }: { payload: Record<string, unknown> }) {
  const fields = retrievalFields(retrievalLabels(payload, ""));
  return Object.entries(fields).map(([name, value]) => value ? (
    <div key={name} className="detail-kv"><span>{name}</span><strong>{value}</strong></div>
  ) : null);
}

export function RetrievalOverview({ summary }: { summary: ReturnType<typeof buildRetrievalSummary> }) {
  const fields = { Embedding: summary.embeddingLabel, Executor: summary.executorLabel, ...retrievalFields(summary) };
  return (
    <section className="retrieval-overview">
      <div>
        <div className="panel-title inline">Retrieved context</div>
        <p>{summary.eventCount === 0
          ? "No retrieval trace events recorded for this run."
          : `${summary.eventCount} retrieval events, ${summary.memoryCount} memories, ${summary.matchedChunkCount} matched children, ${summary.chunkCount} model-context chunks.`}</p>
      </div>
      {summary.eventCount > 0 && Object.entries(fields).map(([name, value]) => (
        <div className="retrieval-model" key={name}><span>{name}</span><strong>{value}</strong></div>
      ))}
    </section>
  );
}

export function RetrievedContext({ payload }: { payload: Record<string, unknown> }) {
  const readOnly = useWorkspaceReadOnly();
  const [memoryId, setMemoryId] = useState<string | null>(null);
  const memories = retrievedMemories(payload);
  const chunks = retrievedChunks(payload);
  if (memories.length === 0 && chunks.length === 0) return null;
  return (
    <div className="retrieved-context">
      {memories.length > 0 ? (
        <div>
          <div className="retrieved-context-title">Retrieved memories</div>
          <div className="retrieved-list">
            {memories.map((memory, index) => {
              const id = typeof memory.id === "string" ? memory.id : "";
              return (
                <article className="retrieved-item" key={`${id}-${index}`}>
                  <div className="retrieved-item-header">
                    <strong>{memory.kind || "memory"}</strong>
                    <span>{formatScore(memory.score ?? memory.similarity)}</span>
                  </div>
                  <p>{memory.content}</p>
                  <div className="retrieved-memory-footer">
                    <small>{id}</small>
                    {id ? <button className="secondary-action" type="button" disabled={readOnly} onClick={() => setMemoryId(id)}><Pencil size={14} aria-hidden="true" /> Correct memory</button> : null}
                  </div>
                </article>
              );
            })}
          </div>
        </div>
      ) : null}
      {memoryId ? <MemoryMutationDialog key={memoryId} memoryId={memoryId} initialMode="replace" onClose={() => setMemoryId(null)} /> : null}
      {chunks.length > 0 ? (
        <div>
          <div className="retrieved-context-title">Retrieved knowledge chunks</div>
          <div className="retrieved-list">
            {chunks.map((chunk, index) => (
              <article className="retrieved-item" key={`${chunk.chunk_id ?? "chunk"}-${index}`}>
                <div className="retrieved-item-header">
                  <strong>
                    {chunk.document_title || "Untitled document"}
                    {typeof chunk.chunk_index === "number" ? ` #${chunk.chunk_index + 1}` : ""}
                  </strong>
                  <span>{formatScore(chunk.rerank_score ?? chunk.score ?? chunk.similarity)}</span>
                </div>
                <p>{chunk.content}</p>
                <small>
                  {[
					chunk.source_id ? `[${chunk.source_id}]` : "",
                    sourceDetailsLabel(chunk),
                    chunk.context_role ? contextRoleLabel(chunk.context_role) : "",
                    chunk.merged_chunk_count && chunk.merged_chunk_count > 1 ? `${chunk.merged_chunk_count} source chunks` : "",
                    chunk.vector_rank ? `semantic #${chunk.vector_rank}` : "",
                    chunk.lexical_rank ? `keyword #${chunk.lexical_rank}` : "",
                    chunk.fusion_rank ? `fusion #${chunk.fusion_rank}` : "",
                    chunk.rerank_rank ? `rerank #${chunk.rerank_rank}` : "",
                    chunk.rrf_score ? `RRF ${chunk.rrf_score.toFixed(6)}` : "",
                    chunk.lexical_boost ? `lexical +${chunk.lexical_boost.toFixed(3)}` : "",
                  ]
                    .filter(Boolean)
                    .join(" - ")}
                </small>
              </article>
            ))}
          </div>
        </div>
      ) : null}
    </div>
  );
}

export function buildRetrievalSummary(events: RunEvent[]) {
  const explicit = events.filter((event) => event.type === "retrieval.completed");
  const retrievalEvents = explicit.length ? explicit : events.filter(({ payload }) =>
    retrievedMemories(payload).length || retrievedChunks(payload).length);
  let memoryCount = 0, chunkCount = 0, matchedChunkCount = 0;
  for (const { payload } of retrievalEvents) {
    memoryCount += retrievedMemories(payload).length;
    chunkCount += retrievedChunks(payload).length;
    matchedChunkCount += "matched_chunk_count" in payload
      ? numberPayload(payload, "matched_chunk_count")
      : Array.isArray(payload.matched_chunks) ? payload.matched_chunks.length : 0;
  }
  const firstPayload = retrievalEvents[0]?.payload ?? {};
  const provider = stringPayload(firstPayload, "embedding_provider");
  const model = stringPayload(firstPayload, "embedding_model");
  const dimensions = numberPayload(firstPayload, "embedding_dimensions");
  const executor = firstNonEmpty(events.map((event) => stringPayload(event.payload, "executor")));
  const framework = firstNonEmpty(events.map((event) => stringPayload(event.payload, "framework")));
  return {
    eventCount: retrievalEvents.length,
    memoryCount,
    chunkCount,
    matchedChunkCount,
    embeddingLabel: provider || model ? [provider, model, dimensions ? `${dimensions}d` : ""].filter(Boolean).join(" / ") : "not recorded",
    executorLabel: executor || framework ? [executor, framework].filter(Boolean).join(" / ") : "not recorded",
    ...retrievalLabels(firstPayload, "not recorded")
  };
}

function contextSelectionLabel(selection: ContextSelectionInfo) {
  const transformation = selection.transformation;
  const transformationLabel = transformation
    ? ` / context ${transformation.input_chunks} to ${transformation.output_chunks} / ${transformation.duplicates_removed} duplicates / ${transformation.adjacent_merges} merges`
    : "";
  return `${selection.version} / ${selection.tokens_used.toLocaleString()} of ${selection.max_tokens.toLocaleString()} tokens / ${selection.parent_chunks} parent / ${selection.adjacent_chunks} adjacent${transformationLabel}`;
}

function contextRoleLabel(role: string) {
  switch (role) {
    case "parent":
      return "parent context";
    case "adjacent":
      return "adjacent context";
    default:
      return "matched child";
  }
}

function knowledgeSecurityLabel(security: KnowledgeSecurityInfo) {
  const reasons = Array.from(new Set((security.decisions ?? []).flatMap((decision) => decision.reasons ?? [])));
  const reasonLabel = reasons.length > 0 ? ` / ${reasons.join(", ")}` : "";
  return `${security.policy_version} / checked ${security.checked_candidates} / blocked ${security.blocked_candidates}${reasonLabel}`;
}

function fusionLabel(fusion: Partial<FusionInfo>) {
  const algorithm = fusion.algorithm?.toUpperCase() || "RRF";
  const version = fusion.version || "unversioned";
  const rankConstant = typeof fusion.rank_constant === "number" ? `k=${fusion.rank_constant}` : "k=?";
  const weights =
    typeof fusion.dense_weight === "number" && typeof fusion.lexical_weight === "number"
      ? `semantic ${fusion.dense_weight.toFixed(1)} / keyword ${fusion.lexical_weight.toFixed(1)}`
      : "weights not recorded";
  return `${algorithm} / ${version} / ${rankConstant} / ${weights}`;
}

function rerankerLabel(reranker: RerankerInfo) {
  const identity = [
    reranker.algorithm || "unknown",
    reranker.version || "unversioned",
    `config ${reranker.config_version || "unversioned"}`
  ];
  const provider = [reranker.provider, reranker.model].filter(Boolean).join(" / ");
  if (provider) {
    identity.push(provider);
  }
  return identity.join(" / ");
}

function relevanceGateLabel(gate: RelevanceGateInfo) {
  const threshold = Number.isFinite(gate.minimum_evidence_coverage)
    ? ` / evidence coverage ≥ ${gate.minimum_evidence_coverage.toFixed(2)}`
    : "";
  return `${gate.policy || "unknown"} / ${gate.version || "unversioned"} / config ${gate.config_version || "unversioned"}${threshold}`;
}

function retrievedMemories(payload: Record<string, unknown>): RetrievedMemoryPayload[] {
  return arrayPayload<RetrievedMemoryPayload>(payload.retrieved_memories);
}

function retrievedChunks(payload: Record<string, unknown>): RetrievedChunkPayload[] {
  return arrayPayload<RetrievedChunkPayload>(payload.retrieved_chunks);
}

function arrayPayload<T>(value: unknown): T[] {
  return Array.isArray(value) ? (value as T[]) : [];
}

export function stringPayload(payload: Record<string, unknown>, key: string) {
  const value = payload[key];
  return typeof value === "string" ? value : "";
}

function numberPayload(payload: Record<string, unknown>, key: string) {
  const value = payload[key];
  return typeof value === "number" && Number.isFinite(value) ? value : 0;
}

function firstNonEmpty(values: string[]) {
  return values.find((value) => value.trim()) ?? "";
}

function formatScore(value: unknown) {
  const numberValue = typeof value === "number" ? value : Number(value ?? 0);
  return Number.isFinite(numberValue) ? numberValue.toFixed(3) : "n/a";
}

function sourceDetailsLabel(chunk: RetrievedChunkPayload) {
  const details = [
    chunk.source_chunk_ids?.length ? `chunks ${chunk.source_chunk_ids.join(", ")}` : chunk.chunk_id,
    chunk.section_path?.join(" > "),
    sourceRangeLabel(chunk.start_offset, chunk.end_offset),
    shortSourceLabel("version", chunk.document_version),
    shortSourceLabel("hash", chunk.content_hash)
  ].filter(Boolean);
  return details.length > 0 ? `Source details: ${details.join(" / ")}` : "";
}

function sourceRangeLabel(start: number | undefined, end: number | undefined) {
  return typeof start === "number" && typeof end === "number" && end > start ? `bytes ${start}-${end}` : "";
}

function shortSourceLabel(label: string, value: string | undefined) {
  if (!value) return "";
  const normalized = value.startsWith("sha256:") ? value.slice(7) : value;
  return `${label} ${normalized.slice(0, 12)}`;
}
