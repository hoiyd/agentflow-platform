package store

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"time"

	"agentflow-platform/apps/api/internal/domain"
)

const agentColumns = `id, COALESCE(workspace_id::text,''), is_template, name, description,
	system_prompt, routing_hints, tools, skills, memory_enabled, retrieval_enabled,
	executor, deleted_at, created_at, updated_at, skill_policies`

func (s *PostgresStore) ListAgents() ([]domain.Agent, error) {
	return queryRows(s.db, scanAgent, `
		SELECT `+agentColumns+`
		FROM agents
		WHERE deleted_at IS NULL
		ORDER BY created_at ASC`)
}

func (s *PostgresStore) ListAgentsByWorkspace(workspaceID string) ([]domain.Agent, error) {
	return queryRows(s.db, scanAgent, `SELECT `+agentColumns+` FROM agents
		WHERE deleted_at IS NULL AND (workspace_id=$1 OR is_template) ORDER BY is_template,created_at,id`, workspaceID)
}

func (s *PostgresStore) GetAgentInWorkspace(workspaceID, id string) (domain.Agent, bool, error) {
	return optionalRow(scanAgent(s.db.QueryRow(`SELECT `+agentColumns+` FROM agents
		WHERE id=$2 AND (workspace_id=$1 OR is_template)`, workspaceID, id)))
}

func (s *PostgresStore) CreateAgent(agent domain.Agent) (domain.Agent, error) {
	now := time.Now().UTC()
	agent.ID = strings.TrimSpace(agent.ID)
	if agent.ID == "" {
		agent.ID = NewID("agent")
	}
	agent.CreatedAt, agent.UpdatedAt = now, now
	args, err := agentWriteArgs(&agent)
	if err != nil {
		return domain.Agent{}, err
	}
	_, err = s.db.Exec(`INSERT INTO agents (id, name, description, system_prompt, routing_hints, tools, skills,
		memory_enabled, retrieval_enabled, executor, updated_at, skill_policies, created_at, workspace_id, is_template, deleted_at)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,NULL)`,
		append(args, agent.CreatedAt, nullString(agent.WorkspaceID), agent.IsTemplate)...)
	return agent, err
}

func agentWriteArgs(agent *domain.Agent) ([]any, error) {
	agent.Name = strings.TrimSpace(agent.Name)
	if agent.Name == "" {
		return nil, errors.New("agent name is required")
	}
	agent.Description = strings.TrimSpace(agent.Description)
	agent.SystemPrompt = strings.TrimSpace(agent.SystemPrompt)
	agent.Tools = NormalizeTools(agent.Tools)
	*agent = domain.NormalizeAgentConfig(*agent)
	return []any{agent.ID, agent.Name, agent.Description, agent.SystemPrompt,
		jsonColumn{agent.RoutingHints}, jsonColumn{agent.Tools}, jsonColumn{agent.Skills},
		agent.MemoryEnabled, agent.RetrievalEnabled, agent.Executor, agent.UpdatedAt, jsonColumn{agent.SkillPolicies}}, nil
}

func (s *PostgresStore) GetAgent(id string) (domain.Agent, bool, error) {
	row := s.db.QueryRow(`
		SELECT `+agentColumns+`
		FROM agents
		WHERE id = $1`, id)
	return optionalRow(scanAgent(row))
}

func (s *PostgresStore) UpdateAgent(agent domain.Agent) (domain.Agent, error) {
	existing, ok, err := s.GetAgent(agent.ID)
	if err != nil {
		return domain.Agent{}, err
	}
	if !ok {
		return domain.Agent{}, errors.New("agent not found")
	}
	if existing.IsTemplate {
		return domain.Agent{}, errors.New("built-in templates are read-only; create a Workspace copy")
	}
	agent.WorkspaceID = existing.WorkspaceID
	agent.IsTemplate = false

	agent.Archived = existing.Archived
	agent.CreatedAt = existing.CreatedAt
	agent.UpdatedAt = time.Now().UTC()
	args, err := agentWriteArgs(&agent)
	if err != nil {
		return domain.Agent{}, err
	}
	_, err = s.db.Exec(`UPDATE agents SET name=$2, description=$3, system_prompt=$4, routing_hints=$5,
		tools=$6, skills=$7, memory_enabled=$8, retrieval_enabled=$9, executor=$10,
		updated_at=$11, skill_policies=$12 WHERE id=$1`, args...)
	return agent, err
}

func (s *PostgresStore) ArchiveAgent(id string) error {
	id = strings.TrimSpace(id)
	agent, ok, err := s.GetAgent(id)
	if err != nil {
		return err
	}
	if !ok {
		return ErrNotFound("agent")
	}
	if agent.IsTemplate {
		return errors.New("default agents cannot be archived")
	}
	now := time.Now().UTC()
	result, err := s.db.Exec(`
		UPDATE agents
		SET deleted_at = $1, updated_at = $1
		WHERE id = $2`,
		now, id)
	if err != nil {
		return err
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if affected == 0 {
		return errors.New("agent not found")
	}
	return nil
}

func (s *PostgresStore) seedDefaultAgents(ctx context.Context) error {
	for _, agent := range DefaultAgents(time.Now().UTC()) {
		existing, ok, err := s.GetAgent(agent.ID)
		if err != nil {
			return err
		}
		// Existing global profiles may contain private edits. Never turn them into
		// shared templates or overwrite them while bootstrapping the new schema.
		if ok && !existing.IsTemplate {
			agent.ID = "template_" + strings.TrimPrefix(agent.ID, "agent_")
		}
		hints, tools := jsonColumn{agent.RoutingHints}, jsonColumn{agent.Tools}
		_, err = s.db.ExecContext(ctx, `INSERT INTO agents(id,name,description,system_prompt,routing_hints,tools,skills,memory_enabled,retrieval_enabled,executor,is_template,created_at,updated_at)
  VALUES($1,$2,$3,$4,$5,$6,'[]', $7,$8,$9,true,$10,$10) ON CONFLICT(id) DO NOTHING`, agent.ID, agent.Name, agent.Description, agent.SystemPrompt, hints, tools, agent.MemoryEnabled, agent.RetrievalEnabled, agent.Executor, agent.CreatedAt)
		if err != nil {
			return err
		}
	}
	return nil
}

func scanAgent(row scanner) (domain.Agent, error) {
	var agent domain.Agent
	var deletedAt sql.NullTime
	if err := row.Scan(&agent.ID, &agent.WorkspaceID, &agent.IsTemplate, &agent.Name, &agent.Description,
		&agent.SystemPrompt, jsonColumn{&agent.RoutingHints}, jsonColumn{&agent.Tools}, jsonColumn{&agent.Skills},
		&agent.MemoryEnabled, &agent.RetrievalEnabled, &agent.Executor, &deletedAt, &agent.CreatedAt,
		&agent.UpdatedAt, jsonColumn{&agent.SkillPolicies}); err != nil {
		return domain.Agent{}, err
	}
	agent.Archived = deletedAt.Valid
	return domain.NormalizeAgentConfig(agent), nil
}
