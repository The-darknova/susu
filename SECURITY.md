# Security Policy

## Threat Model & Built-In Safeguards

Susu orchestrates local CLI AI agents that can read files, execute commands, and open pull requests. By design:

- **Localhost binding**: `susu serve` binds to `127.0.0.1` by default and is intended for single-user local workstations (no multi-tenant auth layer is bundled). Do not expose the daemon port directly to untrusted networks without an authenticating reverse proxy.
- **Isolated Git worktrees**: Coding tasks run in external worktrees under `~/.local/share/susu/worktrees/`, keeping your primary working checkouts clean until you inspect the diff and explicitly approve.
- **Two-tier `system_ops` safety gate**: Non-destructive diagnostics and user-space fixes can run automatically, while privileged (`pkexec`, never `sudo`) or destructive actions are returned as `proposed_actions[]` and require explicit Human Gate confirmation (`susu instruct` or Web Board UI) before execution.
- **Fail-closed evidence**: Coding and proof bundles enforce matching `commit_sha`, SHA-256 digests, and non-empty media/test checks before reaching `HUMAN_GATE`.
- **Hard budget & loop caps**: Quota floors, turn caps, timeouts, and SHA-256 cycle breakers are enforced in Go orchestrator code rather than prompts.

## Supported Versions

Security fixes target the latest commit on `main`.

## Reporting a Vulnerability

Please **do not** open a public GitHub issue for security vulnerabilities.

Report security issues privately via GitHub Security Advisories:
- https://github.com/The-darknova/susu/security/advisories/new

Include reproduction steps, affected component/files, and potential impact so we can verify and release a fix promptly.
