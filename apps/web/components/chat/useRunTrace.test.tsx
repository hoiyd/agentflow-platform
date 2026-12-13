import { act, renderHook } from "@testing-library/react";
import { expect, it } from "vitest";
import { useRunTrace } from "./useRunTrace";

it("clears the Loop trace when a different run is selected", () => {
  const { result } = renderHook(() => useRunTrace());
  act(() => {
    result.current.setCollaborationSteps([{role:"act", status:"completed"}]);
  });
  act(() => result.current.reset());
  expect(result.current.collaborationSteps).toEqual([]);
});
