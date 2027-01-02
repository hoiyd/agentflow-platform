import { act, cleanup, fireEvent, render, screen, within } from "@testing-library/react";
import { afterEach, beforeEach, expect, it, vi } from "vitest";
import { MemoryPanel } from "./MemoryPanel";
import { useMemoryWorkbench } from "./useMemoryWorkbench";

const memory = { id: "1", kind: "fact", content: "Saved fact", version: 1, created_at: "2026-09-01T00:00:00Z" };
const match = { memory, score: 0.9, similarity: 0.87, recency_boost: 0.03 };
const request = vi.fn<typeof fetch>();

beforeEach(() => vi.stubGlobal("fetch", request.mockReset()));
afterEach(() => {
  cleanup();
  vi.unstubAllGlobals();
});

function Workbench({ open = true }) {
  const model = useMemoryWorkbench();
  return open ? <MemoryPanel model={model} /> : null;
}

function search() {
  fireEvent.change(screen.getByLabelText("Memory search query"), { target: { value: "fact" } });
  fireEvent.click(screen.getByRole("button", { name: "Search" }));
}

it("loads only on opening Memory, with actions but no ranking until search", async () => {
  request.mockResolvedValueOnce(Response.json([memory]))
    .mockResolvedValueOnce(Response.json([match]))
    .mockResolvedValueOnce(Response.json([]));
  const view = render(<Workbench open={false} />);
  expect(request).not.toHaveBeenCalled();
  view.rerender(<Workbench />);
  const row = await screen.findByRole("article");
  expect(request).toHaveBeenCalledTimes(1);
  expect(row.textContent).toContain(memory.content);
  expect(row.querySelector(".memory-rank, code")).toBeNull();
  expect(row.textContent).not.toMatch(/Similarity|Recency/);
  for (const name of ["Correct memory", "Delete memory", "Memory history"]) {
    expect(within(row).getByRole("button", { name })).toBeTruthy();
  }
  search();
  expect(await screen.findByText("Similarity 0.870")).toBeTruthy();
  expect(screen.getByText("0.900")).toBeTruthy();
  fireEvent.click(screen.getByRole("button", { name: "Back to recent" }));
  expect(await screen.findByText("No saved memories.")).toBeTruthy();
  expect(screen.queryByRole("article")).toBeNull();
});

it("distinguishes load and search failures from empty results and allows recovery", async () => {
  request.mockResolvedValueOnce(new Response(null, { status: 503 }))
    .mockResolvedValueOnce(Response.json([memory]))
    .mockResolvedValueOnce(new Response(null, { status: 502 }));
  render(<Workbench />);
  expect((await screen.findByRole("alert")).textContent).toContain("503");
  expect(screen.queryByText("No saved memories.")).toBeNull();
  fireEvent.click(screen.getByRole("button", { name: "Refresh recent memories" }));
  await screen.findByRole("article");
  search();
  expect((await screen.findByRole("alert")).textContent).toContain("502");
  expect(screen.queryByText("No matching memory.")).toBeNull();
  expect(screen.queryByRole("article")).toBeNull();
});

it("ignores a late list after search and a late search after saving", async () => {
  const recent = Promise.withResolvers<Response>();
  const pending = Promise.withResolvers<Response>();
  const created = { ...memory, id: "2", content: "New fact" };
  request.mockReturnValueOnce(recent.promise).mockReturnValueOnce(pending.promise)
    .mockResolvedValueOnce(Response.json(created)).mockResolvedValueOnce(Response.json([created]));
  render(<Workbench />);
  search();
  await act(async () => recent.resolve(Response.json([memory])));
  expect(screen.queryByRole("article")).toBeNull();
  fireEvent.change(screen.getByLabelText("Content"), { target: { value: created.content } });
  fireEvent.click(screen.getByRole("button", { name: "Save memory" }));
  await screen.findByRole("article");
  await act(async () => pending.resolve(Response.json([match])));
  expect(screen.getByRole("article").textContent).toContain(created.content);
  expect(screen.queryByText(memory.content)).toBeNull();
});
