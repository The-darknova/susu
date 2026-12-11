# Agent Factory Roadmap

## Phase 1: Core Engine & Browser Proof (Completed)
- Pure-Go SQLite state machine and isolated Git worktrees under `~/.local/share/agent-factory/worktrees/`
- `agy` and `grok` headless adapters (`stream-json` + `--json-schema`)
- Quota poller (`agy usage`), 4-tier model router, and SHA-256 cycle breaker
- 2-layer real browser engine: `agent-browser` CLI + Playwright `.mp4`/`.png` proof runner with fail-closed `ValidateEvidence`
- Embedded React/Vite Kanban Web Board + `factory` CLI + `gh pr create` push gate

## Phase 2: Universal Task Engine & Grouped Review (Completed)
- Deterministic `TaskKind` routing (`quick`, `research`, `docs`, `system_ops`, `coding`) with optional `--repo`
- Universal 6-lane Kanban (`Inbox`, `Planning`, `Running`, `Auditing`, `Review`, `Done`) + `sub_stage`
- Option A grouped parent-child execution sharing a single parent branch/worktree with dropdown/accordion review
- Interactive Human Gate (`validate` and free-text `instruct` backed by `task_messages` memory and selective subtask redo)
- Polymorphic fail-closed evidence validation (`ValidateEvidenceByKind`) and two-tier `system_ops` safety gating

## Phase 3: Fleet & Ecosystem Hardening
- Per-repo `.factory.yaml` override profiles (custom build/dev/test commands and protected path rules)
- Webhook triggers from GitHub Issues / Linear
- Automated nightly dependency/security audit cards under strict off-peak quota budgets
