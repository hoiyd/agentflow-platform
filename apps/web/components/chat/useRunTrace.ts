import { useState } from "react";
import type { AutonomousProgress } from "./AutonomousPanel";
import type { CollaborationStepView } from "./CollaborationPanels";

export function useRunTrace() {
  const [collaborationSteps, setCollaborationSteps] = useState<CollaborationStepView[]>([]);
  const [autonomousProgress, setAutonomousProgress] = useState<AutonomousProgress | null>(null);

  function reset() {
    setCollaborationSteps([]);
    setAutonomousProgress(null);
  }

  function restore(previous: {
    collaborationSteps: CollaborationStepView[]; autonomousProgress: AutonomousProgress | null;
  }) {
    setCollaborationSteps(previous.collaborationSteps);
    setAutonomousProgress(previous.autonomousProgress);
  }

  return {
    collaborationSteps, setCollaborationSteps, autonomousProgress, setAutonomousProgress, reset, restore
  };
}
