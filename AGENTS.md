# Agent Factory - Engineering Guide

Single source of truth for AI agents and human contributors working in `agent-factory`.

## Purpose

`agent-factory` is a local-first autonomous multi-agent orchestration daemon, CLI, and embedded Web Control Board built in Go + React/Vite. It accepts natural-language tasks (`quick`, `research`, `docs`, `system_ops`, `coding`), routes them through Planner -> Runners -> optional Cross-Lab Auditor -> Interactive Human Gate, isolates coding worktrees, enforces hard quota floors and cycle breakers, and produces polymorphic fail-closed evidence bundles (including Chromium video/screenshot proof for web coding tasks).

## Repository Map

| Path | Responsibility |
| :--- | :--- |
| `cmd/factory/` | CLI entrypoint (`serve`, `add`, `status`, `inspect`, `watch`, `attach`, `validate`, `instruct`, `approve`, `reject`, `pause`, `resume`, `config`, `service`, `doctor`) |
| `.agents/skills/agent-factory/` | Bundled agent control skill symlinked into `~/.agents/skills/agent-factory` by `make install` |
| `internal/store/` | SQLite persistence (WAL mode), universal task state machine, `task_messages` thread history, run logs, evidence records, SSE pub/sub |
| `internal/worktree/` | Isolated Git worktree lifecycle (`~/.local/share/agent-factory/worktrees/`), file-overlap locks, local merge, `gh pr create` |
| `internal/quota/` | `agy usage` TSV poller, YAML stage router (`~/.config/agent-factory/stages.yaml`), quota floor gate, SHA-256 cycle breaker |
| `internal/adapters/` | Headless `agy` and `grok` runners (`stream-json` + `--json-schema`) and structured contracts (`TaskSpec`, `RunnerReport`, `HumanGateDirective`) |
| `internal/proof/` | Deterministic verify runner, ephemeral port pool, Playwright + `ffmpeg` live proof, polymorphic fail-closed `ValidateEvidenceByKind` |
| `internal/orchestrator/` | Background state-machine loop driving cards through `TaskKind` pipelines, Option A parent-child grouping, `system_ops` gating, and Human Gate directives |
| `internal/server/` | Embedded React/Vite static server, REST API, SSE stream, HTTP Range media streaming |
| `runners/` | Bun + Playwright proof capture script (`playwright-proof.ts`) |
| `web/` | React + Vite + TypeScript Kanban board, Quota HUD, and Human Gate video/screenshot reviewer |
| `docs/` | Architecture Decision Records (`docs/adr/`) and roadmap (`docs/ROADMAP.md`) |

## Toolchain & Commands

- **Go**: `go1.27+` with pure-Go SQLite (`modernc.org/sqlite`). Never introduce CGO requirements.
- **Frontend & Runners**: Always use `bun` (never `npm` or `yarn`).
- **Build & Verify**:
  - `make build-web` - build the React/Vite UI into `internal/server/dist` (or `web/dist` embedded into Go)
  - `make build` - build `bin/factory` with embedded Web UI
  - `make test` - run `go test -race ./...`
  - `make lint` - run `go vet ./...` and frontend `tsc --noEmit`
  - `make check` - full lint, test, and build gate
  - `make install` - symlink `bin/factory` to `~/.local/bin/factory` and `.agents/skills/agent-factory` to `~/.agents/skills/agent-factory`

## Core Invariants

1. **No target repo pollution**: Worktrees are always created under `~/.local/share/agent-factory/worktrees/`.
2. **Fail-closed evidence**: Never promote a card to `HUMAN_GATE` unless `ValidateEvidence` confirms matching `commit_sha`, valid SHA-256 file hashes, zero console errors (for web targets), and non-zero video duration via `ffprobe`.
3. **Cross-lab audit**: The auditor model family must always differ from the builder model family (`agy` <-> `grok`).
4. **Hard budget governance**: Quota floors, turn caps, and SHA-256 cycle breakers live in Go orchestrator code, never in prompts.
5. **Documentation**: See `docs/ROADMAP.md`, `docs/adr/0001-initial-architecture.md`, and `docs/adr/0002-universal-task-engine.md`.
