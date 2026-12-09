# Agent Factory Roadmap

## Phase 1: Core Engine & Browser Proof (Current)
- Pure-Go SQLite state machine (`INTAKE -> PLANNING -> READY -> BUILDING -> VERIFYING -> STATIC_AUDIT -> LIVE_PROOF -> HUMAN_GATE -> MERGED`)
- Isolated Git worktrees under `~/.local/share/agent-factory/worktrees/`
- `agy` and `grok` headless adapters (`stream-json` + `--json-schema`)
- Quota poller (`agy usage`), 4-tier model router, and SHA-256 cycle breaker
- 2-layer real browser engine: `agent-browser` CLI + Playwright `.mp4`/`.png` proof runner with fail-closed `ValidateEvidence`
- Embedded React/Vite Kanban Web Board + `factory` CLI + `gh pr create` push gate

## Phase 2: Multi-Repo Scheduling & Epics
- Epic decomposition into linked DAG child cards with cross-card dependency unblocking
- Per-repo `.factory.yaml` override profiles (custom build/dev/test commands and protected path rules)
- `herdr-app` / `hc` optional pane attachment for live terminal debugging

## Phase 3: Remote & Fleet Hardening
- Webhook triggers from GitHub Issues / Linear
- Automated nightly dependency/security audit cards under strict off-peak quota budgets
