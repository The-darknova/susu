# ADR 0002: Universal Planner-Routed Task Engine

- Status: Accepted
- Date: 2026-12-11

## Context

`agent-factory` originally assumed every card targeted a local Git repository and followed a fixed coding pipeline (`INTAKE -> PLANNING -> READY -> BUILDING -> VERIFYING -> STATIC_AUDIT -> LIVE_PROOF -> HUMAN_GATE -> MERGED`). While robust for software engineering, that model forced unnecessary worktree setup, Playwright captures, and PR approval on non-coding workflows such as quick answers, research, documentation writing, and system troubleshooting.

## Decision

1. **Deterministic Typed `TaskKind` Routing**:
   - Users submit natural-language requests (with optional `repo_path` and `task_kind: auto`).
   - The Planner classifies each task into an explicit `TaskKind`: `quick`, `research`, `docs`, `system_ops`, or `coding`, along with `needs_audit`, `guidelines` (for Runners), and `checklist` (for the Auditor).
   - `quick` tasks skip audit by default unless requested; `coding` tasks always enforce full verification, cross-lab audit, and live proof.

2. **6-Lane Universal Kanban + `sub_stage`**:
   - Top-level board lanes standardize on: `Inbox` (`INTAKE`), `Planning` (`PLANNING`/`READY`), `Running` (`RUNNING`/`BUILDING`/`VERIFYING`), `Auditing` (`AUDITING`/`STATIC_AUDIT`/`LIVE_PROOF`), `Review` (`HUMAN_GATE`), and `Done` (`DONE`/`MERGED`/`BLOCKED`/`CANCELLED`).
   - Detailed execution steps appear via `sub_stage` badges rather than cluttering the board with coding-only columns.

3. **Option A Grouped Parent-Child Execution**:
   - When the Planner decomposes a task into 2-6 DAG subtasks, child cards remain grouped under the parent card (collapsed inside a card dropdown and an accordion in the drawer) while the parent stays in `RUNNING` (`waiting_children`).
   - For `coding`, subtasks share the parent's single Git branch and worktree (`~/.local/share/agent-factory/worktrees/`), serialized per parent via `parentMu`. Only the parent owns worktree cleanup and unified `VERIFYING -> LIVE_PROOF -> HUMAN_GATE` aggregation.

4. **Interactive Human Gate with Threaded Memory (`task_messages`)**:
   - `HUMAN_GATE` supports both one-click `Validate & Done` (`POST /api/tasks/{id}/validate`) and a free-text Command/Instruction box (`POST /api/tasks/{id}/instruct`) backed by persistent `task_messages`.
   - The Planner reads the full conversation thread plus all grouped subtasks to either answer directly (`direct_reply`), execute finalizer actions (`create_pr`, `push_branch`, `merge_local`, `export_file`, `run_approved_cmd`, `mark_done`), or selectively redo/revalidate affected subtasks (`replan_loop`) with automatic downstream cascade.

5. **Two-Tier `system_ops` Safety Boundary & Polymorphic Fail-Closed Evidence**:
   - `system_ops` Runners execute Tier 1 diagnostics and safe user-space fixes automatically, while Tier 2 privileged (`pkexec`, never `sudo`) or destructive actions are emitted as `proposed_actions[]` and gated until explicit Human Gate instruction.
   - `ValidateEvidenceByKind` validates `evidence.json` according to each `TaskKind` contract while preserving strict `commit_sha`, SHA-256, console/network, and `ffprobe` checks for `coding`.

## Consequences

- Non-coding tasks work with zero `--repo` flag (`factory add "What is the weather in Paris?"`) and reach `DONE` cleanly without forcing a PR.
- Existing SQLite databases migrate idempotently via `ensureTaskColumns` and `task_messages` creation, and legacy `/approve` + `/reject` flows remain fully supported.
