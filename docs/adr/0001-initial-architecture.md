# ADR 0001: Initial Architecture of agent-factory

- Status: Accepted
- Date: 2026-12-09

## Context

Running single-session coding assistants requires constant human supervision to relay context, trigger tests, perform code reviews, and inspect runtime behavior. We have both `agy` (Gemini/Claude/GPT models with `agy usage` telemetry) and `grok` (Cursor model suite including `grok-4.7` and `composer-2.5`) available locally, along with Chromium and `ffmpeg`.

## Decision

1. **Single-Binary Control Plane in Go**: Use Go (`modernc.org/sqlite`) with an embedded React/Vite Web UI (`//go:embed`) so deployment is a single `factory` binary with zero runtime database dependencies.
2. **External Git Worktrees**: Create isolated worktrees under `~/.local/share/agent-factory/worktrees/` so target repositories remain untouched until a PR is approved.
3. **Cross-Lab Adversarial Auditing**: Separate Builder and Auditor across vendor boundaries (`agy` <-> `grok`) to eliminate shared blind spots.
4. **Two-Layer Real Browser Verification**: Provide `agent-browser` CLI for interactive exploratory auditing by agents, backed by a deterministic Bun/Playwright proof runner (`runners/playwright-proof.ts`) and `ffmpeg` `.mp4` transcoder for fail-closed evidence verification (`evidence.json` bound to `commit_sha` + SHA-256 hashes + `ffprobe` duration check).
5. **Code-Enforced Quota & Cycle Breakers**: Enforce `agy usage` quota floors, `--max-turns`/`--print-timeout` limits, max 2 fix-loop caps, and SHA-256 error-cycle detection deterministically in Go.

## Consequences

- The human acts only at task intake and the final `HUMAN_GATE` (reviewing real video, screenshots, diff, and audit verdict before pushing a PR).
- All state transitions, evidence artifacts, and audit logs persist in SQLite for crash recovery and full traceability.
