# Execution Modes

Use **Single** for a direct answer or **Loop** for repeated observation,
action and review. Loop adds calls and latency; it does not guarantee a better answer.

Mode and continuation protocol freeze in the Run Snapshot. Both modes use the
same Turn Engine, scoped retrieval, Tool Executor, accounting and completion path.

## Comparison

| Dimension | Single | Loop |
| --- | --- | --- |
| Primary use | Focused request handled by one Agent | Open-ended work requiring iterative progress |
| API `mode` | `single` | `autonomous` |
| UI label | Direct / Single agent | Autonomous / Bounded loop |
| Topology | One direct Turn | Repeated Iterations of fixed Stages |
| Human checkpoint | Optional structured clarification | Optional Act clarification or Decide missing-input question |
| Agent selection | One requested/default Agent | One requested/default Agent performs the loop Stages |
| Completion | Direct candidate output | Decide final answer or bounded fallback output |

## Single Mode

Single mode handles one request with one selected Agent and one direct Turn.
There are normally no orchestration Stages. A [structured clarification](structured-clarification.md)
closes the paused Turn and resumes the same Run in a new Turn with its saved model/Tool protocol.

```mermaid
---
config:
  fontFamily: '-apple-system, BlinkMacSystemFont, Segoe UI, Helvetica, Arial, sans-serif'
  themeVariables: {fontSize: 18px}
  flowchart: {curve: linear, nodeSpacing: 28, rankSpacing: 36}
---
flowchart TD
    Run["Single Run"] --> Turn["Direct Turn"]
    Turn --> Retrieve["Retrieve Memory and Knowledge"]
    Retrieve --> Context["Assemble bounded Context"]
    Context --> Model["Model Call"]
    Model -->|Tool calls| Tools["Guarded Tool batch"]
    Tools -->|Paired observations| Context
    Model -->|No Tool calls| Output["Final output candidate"]
    classDef default fill:#ffffff,stroke:#77818c,color:#30363d,stroke-width:1px,rx:4px,ry:4px;
    classDef focus fill:#e9effd,stroke:#2d5fd3,color:#171a1f,stroke-width:1.8px,font-weight:600;
    class Turn,Model focus;
```

Single streams answer chunks immediately. A round that later chooses Tools retracts
provisional commentary with `model.delta.reset`; only the final answer becomes an
assistant Message. Uninterrupted Model/Tool rounds remain one Turn. See the
[bounded Tool loop](../tools/bounded-tool-loop.md) for continuation and stopping rules.

Completed Loop answers and recovered results use one `model.delta`, without
simulated typing. That delivery is not provider token streaming.

## Client Disconnects and Run Continuity

After admission, the Run owns its execution context. Closing or refreshing the
browser ends only that SSE observation; it does not cancel model or Tool work.
An explicit `POST /api/runs/{id}/cancel` remains the cancellation boundary.

The workbench reconnects through `GET /api/runs/{id}/events`: canonical Projection,
durable events after the requested sequence, then live events. Raw `model.delta`
is live-only; [partial-output checkpoints](durable-partial-output.md) restore
committed answer/reasoning prefixes. The persisted Message remains the final answer.

This continuity is process-local: an API process crash still uses the durable
checkpoint and Resume protocol described in [Durable recovery](durable-recovery.md).

## Loop Mode

Loop mode is the bounded iterative path. It repeats one five-Stage Iteration:

```mermaid
---
config:
  fontFamily: '-apple-system, BlinkMacSystemFont, Segoe UI, Helvetica, Arial, sans-serif'
  themeVariables: {fontSize: 18px}
  flowchart: {curve: linear, nodeSpacing: 28, rankSpacing: 36}
---
flowchart TD
    Observe --> Plan
    Plan --> Act
    Act --> Review
    Review --> Decide{"Decide"}
    Decide -->|continue within limits| Observe
    Decide -->|stop| Output["Final output candidate"]
    Decide -->|ask_user| Wait["waiting_for_user"]
    Wait -->|Input / same-Run continuation| Observe
    classDef default fill:#ffffff,stroke:#77818c,color:#30363d,stroke-width:1px,rx:4px,ry:4px;
    classDef focus fill:#e9effd,stroke:#2d5fd3,color:#171a1f,stroke-width:1.8px,font-weight:600;
    class Decide focus;
```

- **Observe** summarizes current state, constraints, risks, and missing facts.
- **Plan** chooses the next concrete action for this Iteration.
- **Act** uses the same bounded Tool loop as Single, with the
  Run's frozen Agent and Tool allowlist. Other iteration Stages cannot call Tools.
- **Review** checks progress and remaining gaps.
- **Decide** returns `continue`, `stop`, or `ask_user` with a reason and optional
  final answer.

Every Stage carries an Iteration number. `run.progress` exposes current
iteration, elapsed active runtime, output characters, Tool usage, effective
limits, and stop reason.

Iterations and accumulated output are Loop-owned limits. Runtime, Tool calls,
model calls, tokens and cost use the effective [Run Budget](run-budget.md);
operation timeouts, cancellation and Conversation single-writer ownership also apply.

When Decide requests information, the Run persists a human-input checkpoint
and enters `waiting_for_user`. Resume continues the same Run from its frozen
Runtime Snapshot and saved Steps. Startup recovery can mark a stale running Run
`failed_recoverable`; the recovery path resumes from persisted loop state.

Loop is not an unbounded background scheduler. The current implementation is a
bounded in-process execution protocol. The Tool Progress Guard handles repeated
typed failures, unchanged read results, and bounded Tool-call oscillation;
distributed scheduling and semantic goal-progress assessment remain outside the
implemented boundary.

For entity semantics, see [Internal terms](../architecture/terms.md). For limits and ownership,
see [Execution controls](execution-controls.md). For package boundaries, see
[Backend architecture](../architecture/backend-architecture.md).
