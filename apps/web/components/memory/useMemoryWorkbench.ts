"use client";

import { useCallback, useRef, useState } from "react";

import {
  createMemory,
  listMemories,
  searchMemories,
  type MemoryInfo,
  type RetrievedMemory,
  type SearchMemoriesInput
} from "../../lib/memory-api";

type Results = {
  mode: "recent" | "search";
  items?: { memory: MemoryInfo; rank?: RetrievedMemory }[];
  error?: string;
};

export function useMemoryWorkbench() {
  const [kind, setKind] = useState("fact");
  const [content, setContent] = useState("");
  const [query, setQuery] = useState("");
  const [limit, setLimit] = useState(10);
  const [results, setResults] = useState<Results>({ mode: "recent" });
  const [lastCreated, setLastCreated] = useState<MemoryInfo | null>(null);
  const [error, setError] = useState("");
  const [isSaving, setIsSaving] = useState(false);
  const [lastChanged, setLastChanged] = useState<MemoryInfo | null>(null);
  const generation = useRef(0);
  const recent = results.mode === "recent";
  const isLoading = !results.items && !results.error;
  const isSearching = !recent && isLoading;
  const count = results.items?.length ?? 0;
  const label = recent ? "recent" : count === 1 ? "match" : "matches";

  const load = useCallback(async (input?: SearchMemoriesInput) => {
    const request = ++generation.current;
    const mode = input ? "search" : "recent";
    setResults({ mode });
    try {
      const items = input
        ? (await searchMemories(input)).map((rank) => ({ memory: rank.memory, rank }))
        : (await listMemories()).map((memory) => ({ memory }));
      if (request === generation.current) setResults({ mode, items });
    } catch (err) {
      if (request === generation.current) {
        setResults({ mode, error: err instanceof Error ? err.message : "Failed to load memories" });
      }
    }
  }, []);

  function applyMemoryChange(memory: MemoryInfo) {
    setLastCreated((item) => item?.id === memory.id ? null : item);
    setLastChanged(memory);
    void load();
  }

  async function saveMemory() {
    const normalizedContent = content.trim();
    if (!normalizedContent || isSaving) {
      return;
    }
    setIsSaving(true);
    setError("");
    try {
      const created = await createMemory({
        kind,
        content: normalizedContent,
        metadata: { source: "manual_workbench" }
      });
      setLastCreated(created);
      setContent("");
      void load();
    } catch (saveError) {
      setError(saveError instanceof Error ? saveError.message : "Failed to save memory");
    } finally {
      setIsSaving(false);
    }
  }

  function search() {
    const normalizedQuery = query.trim();
    if (normalizedQuery && !isSearching) void load({ query: normalizedQuery, limit });
  }

  return {
    applyMemoryChange,
    lastChanged,
    content,
    error,
    status: results.error ? "Load failed" : isLoading ? "Loading..." : `${count} ${label}`,
    isLoading,
    isSaving,
    isSearching,
    kind,
    lastCreated,
    limit,
    load,
    query,
    recent,
    results: results.items ?? [],
    resultsError: results.error,
    saveMemory,
    search,
    setContent,
    setKind,
    setLimit,
    setQuery
  };
}

export type MemoryWorkbenchModel = ReturnType<typeof useMemoryWorkbench>;
