import type { ChatMode, ToolInfo } from "../../lib/api";
import type { useAgentManagement } from "./useAgentManagement";
import type { useCompletionVerification } from "./useCompletionVerification";
import { CompletionVerificationPanel } from "../verification/CompletionVerificationPanel";
import { AgentConfigPanel, isDefaultAgent } from "./AgentConfigPanel";
import { useWorkspaceReadOnly } from "../identity/WorkspaceContext";
import { SelectionMenu } from "../ui/SelectionMenu";

type ChatDialogsProps = {
  manager: ReturnType<typeof useAgentManagement>;
  verification: ReturnType<typeof useCompletionVerification>;
  chatMode: ChatMode;
  isStreaming: boolean;
  tools: ToolInfo[];
};

export function ChatDialogs({ manager, verification, chatMode, isStreaming, tools }: ChatDialogsProps) {
  const readOnly = useWorkspaceReadOnly();
  const {
    activeAgent, agentArchiveCandidate, agentConfigDraft, agentOperationNotice, archivingAgentId,
    isAgentConfigOpen, isCreatingAgent, isNewAgentFormOpen, isSavingAgentConfig, newAgentDraft
  } = manager;
  const canConfigure = !readOnly && chatMode === "single";
  const resources = {
    availableTools: tools, availableSkills: manager.skills, skillsError: manager.skillsError,
    status: manager.agentConfigStatus
  };

  return (
    <>
      {verification.draft ? (
        <div className="modal-backdrop agent-config-modal-backdrop" role="presentation">
          <section aria-label="Verification" aria-modal="true" className="agent-config-dialog verification-config-dialog" role="dialog">
            <CompletionVerificationPanel
              draft={verification.draft}
              error={verification.error}
              onCancel={verification.cancel}
              onChange={verification.change}
              onSave={verification.save}
            />
          </section>
        </div>
      ) : null}
      {canConfigure && isNewAgentFormOpen && newAgentDraft ? (
        <div className="modal-backdrop agent-config-modal-backdrop create-agent-modal-backdrop" role="presentation">
          <section aria-label="Create new agent" aria-modal="true" className="agent-config-dialog" role="dialog">
            <AgentConfigPanel
              actionLabel="Create Agent"
              {...resources}
              draft={newAgentDraft}
              disabled={isStreaming || isCreatingAgent}
              isSaving={isCreatingAgent}
              onCancel={manager.handleCancelNewAgent}
              onChange={manager.updateNewAgentDraft}
              onSave={() => void manager.handleCreateAgent()}
              onToggleTool={manager.toggleNewAgentTool}
              title="Create new agent"
              creationSource={<SelectionMenu label="Copy from" optionsLabel="templates" className="agent-template-select"
                value={manager.newAgentTemplateId} onChange={manager.selectNewAgentTemplate}
                disabled={isStreaming || isCreatingAgent}
                options={[
                  { value: "", label: "Blank agent" },
                  ...manager.agentTemplates.map(agent => ({ value: agent.id, label: agent.name, description: agent.description }))
                ]} />}
            />
          </section>
        </div>
      ) : null}
      {canConfigure && isAgentConfigOpen && activeAgent && !activeAgent.is_template && agentConfigDraft ? (
        <div className="modal-backdrop agent-config-modal-backdrop" role="presentation">
          <section aria-label="Edit agent config" aria-modal="true" className="agent-config-dialog" role="dialog">
            <AgentConfigPanel
              actionLabel="Save Config"
              {...resources}
              canArchive={!isDefaultAgent(activeAgent)}
              draft={agentConfigDraft}
              disabled={isStreaming || isSavingAgentConfig}
              isArchiving={archivingAgentId === activeAgent.id}
              isSaving={isSavingAgentConfig}
              onArchive={manager.handleArchiveAgent}
              onCancel={manager.handleCancelAgentConfig}
              onChange={manager.updateAgentConfigDraft}
              onSave={() => void manager.handleSaveAgentConfig()}
              onToggleTool={manager.toggleAgentConfigTool}
              title="Edit agent config"
            />
          </section>
        </div>
      ) : null}
      {!readOnly && agentArchiveCandidate && !agentArchiveCandidate.is_template ? (
        <div className="modal-backdrop" role="presentation">
          <section aria-labelledby="archive-agent-title" aria-modal="true" className="confirm-dialog" role="dialog">
            <div>
              <span className="dialog-eyebrow">Archive agent</span>
              <h2 id="archive-agent-title">{agentArchiveCandidate.name}</h2>
              <p>This agent will be removed from the active agent list. Existing conversations and replay history will remain available.</p>
            </div>
            <div className="confirm-dialog-actions">
              <button className="secondary-action" disabled={Boolean(archivingAgentId)} onClick={manager.cancelArchiveAgent} type="button">Cancel</button>
              <button className="danger-primary" disabled={Boolean(archivingAgentId)} onClick={() => void manager.confirmArchiveAgent()} type="button">
                {archivingAgentId ? "Archiving..." : "Archive Agent"}
              </button>
            </div>
          </section>
        </div>
      ) : null}
      {agentOperationNotice ? (
        <div className="modal-backdrop" role="presentation">
          <section aria-labelledby="agent-operation-notice-title" aria-modal="true" className={`confirm-dialog operation-notice ${agentOperationNotice.tone}`} role="dialog">
            <div>
              <span className="dialog-eyebrow">{agentOperationNotice.tone === "success" ? "Success" : "Action failed"}</span>
              <h2 id="agent-operation-notice-title">{agentOperationNotice.title}</h2>
              <p>{agentOperationNotice.message}</p>
            </div>
            <div className="confirm-dialog-actions">
              <button className="send compact-send" onClick={manager.dismissNotice} type="button">OK</button>
            </div>
          </section>
        </div>
      ) : null}
    </>
  );
}
