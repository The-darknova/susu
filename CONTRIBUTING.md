# Contributing to Susu

Thank you for contributing to **Susu**. Read [AGENTS.md](./AGENTS.md) and the Architecture Decision Records in [docs/adr/](./docs/adr/) before making major changes.

## Prerequisites

- **Go**: `1.27+` (Susu uses pure-Go SQLite via `modernc.org/sqlite`; do not introduce CGO dependencies)
- **Bun**: `1.4+` (always use `bun`, never `npm` or `yarn`, for `web/` and `runners/`)
- **Git**: `2.30+` (used for isolated task worktrees)
- **Optional (for full E2E / live proof)**: `gh`, `ffmpeg`, `ffprobe`, Chromium / Playwright, and at least one CLI coding agent (`agy`, `grok`, `claude`, `codex`, `pi`, `omp`, or `opencode`)

## Local Development Workflow

```sh
make lint        # Run go vet ./... and frontend tsc --noEmit
make test        # Run go test -race ./...
make build       # Build embedded Web UI (web/dist -> internal/server/dist) and bin/susu
make check       # Full gate: lint + test + build
```

For frontend-only iteration while running `susu serve`:

```sh
cd web && bun install && bun run dev
```

## Pull Request Guidelines

1. Keep changes focused and modular; avoid mixing unrelated cleanups with feature work.
2. Add or update unit tests in Go (`*_test.go`) for store, orchestrator, quota, proof, or server changes.
3. Run `make check` cleanly with zero warnings or race failures before opening a pull request.
4. Preserve fail-closed evidence verification and cross-lab audit invariants described in [AGENTS.md](./AGENTS.md).
5. Update documentation in `README.md` or `docs/` if your change alters CLI commands, API routes, or configuration fields.
