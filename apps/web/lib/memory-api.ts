import { apiArray, apiJSON, apiObject, jsonRequest } from "./api-client.ts";
import type { components } from "./api-contract.gen.ts";

type MemorySchemas = components["schemas"];

export type MemoryInfo = MemorySchemas["Memory"];
export type RetrievedMemory = MemorySchemas["RetrievedMemory"];
export type CreateMemoryInput = MemorySchemas["CreateMemoryRequest"];
export type SearchMemoriesInput = MemorySchemas["MemorySearchRequest"];

export async function listMemories(): Promise<MemoryInfo[]> {
  const items = await apiJSON("/api/memories", { cache: "no-store" }, { errorMessage: "Failed to load recent memories" });
  if (!Array.isArray(items)) throw new Error("Invalid recent memories response: expected an array");
  return items;
}

export async function createMemory(input: CreateMemoryInput): Promise<MemoryInfo> {
  return apiObject<MemoryInfo>(
    "/api/memories",
    jsonRequest("POST", input),
    { errorMessage: "Failed to save memory" },
    "memory"
  );
}

export async function searchMemories(input: SearchMemoriesInput): Promise<RetrievedMemory[]> {
  return apiArray<RetrievedMemory>(
    "/api/memories/search",
    jsonRequest("POST", input),
    { errorMessage: "Failed to search memories" }
  );
}

export type MemoryMutation = MemorySchemas["MemoryMutation"];
export type MemoryChange = MemorySchemas["MemoryChange"];
export type MemoryDetail = Omit<MemorySchemas["MemoryDetail"], "changes"> & { changes: MemoryChange[] };
export type MemoryMutationResult = MemorySchemas["MemoryMutationResult"];

export async function getMemory(id: string): Promise<MemoryDetail> {
  const detail = await apiObject<MemorySchemas["MemoryDetail"]>(`/api/memories/${encodeURIComponent(id)}`, { cache: "no-store" },
    { errorMessage: "Failed to load memory", includeErrorBody: true }, "memory detail");
  return { ...detail, changes: Array.isArray(detail.changes) ? detail.changes : [] };
}

export function mutateMemory(id: string, command: MemoryMutation): Promise<MemoryMutationResult> {
  return apiObject<MemoryMutationResult>(`/api/memories/${encodeURIComponent(id)}/mutations`, jsonRequest("POST", command),
    { errorMessage: "Failed to update memory", includeErrorBody: true }, "memory mutation");
}
