---
name: agent-factory
description: Control and operate the agent-factory multi-agent orchestrator, Kanban board, quota/stage routing, and Human Gate evidence reviews using natural language. Trigger whenever the user asks to dispatch tasks to agent-factory, check factory fleet status, inspect videos/screenshots/diffs, approve or reject a PR gate, pause/resume workers, or adjust stages.yaml models and timeouts.
user-invocable: true
---

# agent-factory Control Skill

Use this skill to translate natural-language requests from the user into concrete `factory` CLI commands, HTTP API calls, or `~/.config/agent-factory/stages.yaml` edits.

## 1. First Check: Daemon & Toolchain Health

Before operating on tasks, verify whether the daemon is running on `http://127.0.0.1:4310`:

```sh
curl -fsS http://127.0.0.1:4310/api/health
```

- If it fails (daemon offline): check `factory doctor` and start the daemon in the background (or via `hc run --bg --name factory-daemon factory serve --port 4310` if `hc` is available):
  ```sh
  nohup factory serve --port 4310 > ~/.local/share/agent-factory/daemon.log 2>&1 &
  ```
- Web Control Board URL: `http://127.0.0.1:4310`

## 2. Natural-Language Intent -> Command Mapping

| User Intent | Command / Action |
| :--- | :--- |
| "Start / check health of the factory" | `factory doctor` / `curl -fsS http://127.0.0.1:4310/api/health` |
| "Manage background daemon service" | `factory service [install\|uninstall\|start\|stop\|restart\|status\|logs]` |
| "Run any task (coding, quick, research, docs, system_ops)" | `factory add "<goal>" [--repo <abs-path>] [--kind auto\|quick\|research\|docs\|system_ops\|coding] [--issue <num\|url>] [--type auto\|web\|api\|cli] [--builder <vendor>] [--depends-on id1,id2] [--priority 1-5] [--timeout-profile standard\|extended\|unlimited]` |
| "What is the fleet doing?" / "Show board" | `factory status` (and `curl -fsS http://127.0.0.1:4310/api/quota` for active workers & pause state) |
| "Watch what the agent is doing live" | `factory watch [task-id]` (streams pretty live SSE events, or offline `.jsonl` log) |
| "Open a shell / attach into the agent's worktree" | `factory attach <task-id>` (attaches via `hc` or interactive shell in the worktree) |
| "Inspect task `<id>`" / "Show proof/diff" | `factory inspect <id>` + `curl -fsS http://127.0.0.1:4310/api/tasks/<id>/diff` |
| "Pause / resume the fleet" | `factory pause` / `factory resume` |
| "Validate & mark `<id>` Done" | `factory validate <id>` |
| "Instruct Planner on `<id>` at Review" | `factory instruct <id> "<instruction>"` (open PR, push branch, run approved system command, export report, or redo a subtask) |
| "Send `<id>` back with feedback" | `factory reject <id> --note "<exact user feedback>"` |
| "Retry blocked task `<id>`" | `factory retry <id>` |
| "Cancel / abort task `<id>`" | `factory abort <id>` |
| "Remove finished task `<id>`" | `factory rm <id>` (`DONE`, `MERGED`, or `CANCELLED` only) |
| "Show / init stage AI routing" | `factory config show` / `factory config init` |
| "Generate shell autocompletion" | `factory completion <bash\|zsh\|fish>` |
| "Approve and push `<id>`" | **Follow Section 3 (Safety Gate) first**, then `factory approve <id>` |

## 3. Strict Human Gate Safety Rule

`factory approve <id>` pushes the feature branch to `origin`, runs `gh pr create` with a structured PR body, posts a verification & evidence report comment on the PR (plus a completion comment on any linked GitHub issue), and deletes the isolated worktree.

- **NEVER run `factory approve <id>` without explicit user confirmation** after presenting the verified evidence summary.
- When a task is in `HUMAN_GATE`, summarize these exact fields from `factory inspect <id>`:
  1. **Commit & Branch**: `task.head_sha` and `task.branch_name`
  2. **Cross-Lab Trail**: `runs` table (which `agent`/`model` built, audited, and verified each stage, plus token counts `total_tokens` / `input_tokens` / `output_tokens`)
  3. **Live Runtime Proof**: `evidence.manifest` (`console_errors_count`, `network_errors_count`, `video.duration_sec`, and clickable `file://` paths to `~/.local/share/agent-factory/evidence/<id>/walkthrough.mp4` and screenshots)
  4. **Diff Overview**: summarized from `GET /api/tasks/<id>/diff`
  5. **Web Board Review Link**: `http://127.0.0.1:4310`
- Only run `factory approve <id>` once the user explicitly confirms (e.g. "yes, approve and push").

## 4. Configuring Stage AI Models, Fallbacks, Timeouts & Instructions

Routing and instructions hot-reload before every stage without restarting `factory serve`:

- **Global config**: `~/.config/agent-factory/stages.yaml` (also editable via Web UI **Routing -> Stage Instructions** or `PUT /api/config/stages/{stage}/instructions`)
- **Per-repo override**: `<repo>/.factory/stages.yaml`

Editable keys per stage (`planning`, `building`, `static_audit`, `live_proof`):
- `instructions`: custom role/rule directives prepended before dynamic task context, schemas, and evidence paths (leave empty or reset to use built-in defaults; default `live_proof` requires visual proof of **what changed**, automatically registering `03-*.png` or `feature-walkthrough.mp4` into `evidence.json`).
- `primary` / `fallback` / `cross_lab_fallback`: `{ vendor: <any-vendor>, model: <id>, max_turns: <N>, timeout: <dur>, idle_timeout: <dur> }` (`timeout` defaults to `45m`/`90m` and `idle_timeout` to `8m`/`10m`; `"none"` / `"unlimited"` / `"0"` disables a timeout; per-task overrides use `--timeout-profile standard|extended|unlimited`).
- `enforce_cross_lab: true|false`
- `quota`: `{ min_agy_pct: 20, max_concurrency: 2, max_fix_loops: 2 }`
- `github`: `{ comment_on_issue_claim: true, comment_on_issue_pr: true, post_pr_evidence_comment: true, upload_evidence_gist: true }`
- `vendors`: built-in presets for `agy`, `grok`, `claude`, `codex`, `pi`, `omp`, `opencode`, plus any custom CLI (`bin`, `args` with `{PROMPT}`, `{MODEL}`, `{WORKDIR}`, `{MAX_TURNS}`, `{TIMEOUT}`, `schema_mode: file|inline|prompt`, `schema_flag`, `default_model`).

After editing YAML, verify with `factory config show [--repo <path>]`. See [docs/CLI.md](../../../docs/CLI.md) for the full CLI reference.

## 5. Runtime File Paths

- **SQLite DB**: `~/.local/share/agent-factory/factory.db`
- **Isolated Worktrees**: `~/.local/share/agent-factory/worktrees/`
- **Agent NDJSON Logs**: `~/.local/share/agent-factory/logs/`
- **Evidence Media (`.mp4`, `.png`, `trace.zip`, `evidence.json`)**: `~/.local/share/agent-factory/evidence/<task-id>/`
